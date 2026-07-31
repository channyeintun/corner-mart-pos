package store

import (
	"context"
	"database/sql"
	"fmt"
	"strconv"

	"github.com/channyeintun/pos/internal/models"
	"github.com/channyeintun/pos/internal/money"
)

const shiftSelect = `
	SELECT s.id, s.user_id, COALESCE(u.name, ''), s.opened_at, s.closed_at, s.opening_float_cents,
	       s.counted_cash_cents, s.expected_cash_cents, s.over_short_cents, s.status, s.notes
	FROM shifts s
	LEFT JOIN users u ON u.id = s.user_id`

func scanShift(sc interface{ Scan(...any) error }) (models.Shift, error) {
	var (
		sh                                     models.Shift
		openedAt                               string
		closedAt                               sql.NullString
		float64Cents, counted, expected, delta int64
	)
	err := sc.Scan(&sh.ID, &sh.UserID, &sh.UserName, &openedAt, &closedAt,
		&float64Cents, &counted, &expected, &delta, &sh.Status, &sh.Notes)
	if err != nil {
		return models.Shift{}, err
	}
	sh.OpenedAt = parseTime(openedAt)
	sh.ClosedAt = nullTime(closedAt)
	sh.OpeningFloat = money.Amount(float64Cents)
	sh.CountedCash = money.Amount(counted)
	sh.ExpectedCash = money.Amount(expected)
	sh.OverShort = money.Amount(delta)
	return sh, nil
}

// OpenShift starts a drawer session for a user, or returns the one already
// running for them.
func (s *Store) OpenShift(ctx context.Context, userID int64, openingFloat money.Amount) (models.Shift, error) {
	if existing, err := s.OpenShiftFor(ctx, userID); err == nil {
		return existing, nil
	}
	res, err := s.db.ExecContext(ctx, `
		INSERT INTO shifts (user_id, opened_at, opening_float_cents, status)
		VALUES (?, ?, ?, 'open')`, userID, nowString(), int64(openingFloat))
	if err != nil {
		return models.Shift{}, wrap("open shift", err)
	}
	id, _ := res.LastInsertId()
	return s.Shift(ctx, id)
}

// OpenShiftFor returns the running shift for a user, if any.
func (s *Store) OpenShiftFor(ctx context.Context, userID int64) (models.Shift, error) {
	row := s.db.QueryRowContext(ctx,
		shiftSelect+` WHERE s.user_id = ? AND s.status = 'open' ORDER BY s.id DESC LIMIT 1`, userID)
	sh, err := scanShift(row)
	if err != nil {
		return models.Shift{}, wrap("load open shift", err)
	}
	return s.withShiftTotals(ctx, sh)
}

// AnyOpenShift returns the most recently opened running shift, whoever owns it.
func (s *Store) AnyOpenShift(ctx context.Context) (models.Shift, error) {
	row := s.db.QueryRowContext(ctx, shiftSelect+` WHERE s.status = 'open' ORDER BY s.id DESC LIMIT 1`)
	sh, err := scanShift(row)
	if err != nil {
		return models.Shift{}, wrap("load open shift", err)
	}
	return s.withShiftTotals(ctx, sh)
}

// Shift loads one drawer session with its totals.
func (s *Store) Shift(ctx context.Context, id int64) (models.Shift, error) {
	row := s.db.QueryRowContext(ctx, shiftSelect+` WHERE s.id = ?`, id)
	sh, err := scanShift(row)
	if err != nil {
		return models.Shift{}, wrap("load shift", err)
	}
	return s.withShiftTotals(ctx, sh)
}

// Shifts lists recent drawer sessions with their totals.
func (s *Store) Shifts(ctx context.Context, limit int) ([]models.Shift, error) {
	if limit <= 0 {
		limit = 50
	}
	rows, err := s.db.QueryContext(ctx, shiftSelect+` ORDER BY s.id DESC LIMIT `+strconv.Itoa(limit))
	if err != nil {
		return nil, wrap("list shifts", err)
	}
	defer rows.Close()

	var raw []models.Shift
	for rows.Next() {
		sh, err := scanShift(rows)
		if err != nil {
			return nil, wrap("scan shift", err)
		}
		raw = append(raw, sh)
	}
	if err := rows.Err(); err != nil {
		return nil, wrap("iterate shifts", err)
	}

	out := make([]models.Shift, 0, len(raw))
	for _, sh := range raw {
		filled, err := s.withShiftTotals(ctx, sh)
		if err != nil {
			return nil, err
		}
		out = append(out, filled)
	}
	return out, nil
}

// withShiftTotals fills the sales, refund, and cash-movement aggregates.
func (s *Store) withShiftTotals(ctx context.Context, sh models.Shift) (models.Shift, error) {
	var (
		count                    int
		total, cash, card, other int64
	)
	err := s.db.QueryRowContext(ctx, `
		SELECT COUNT(DISTINCT sa.id),
		       COALESCE(SUM(sa.total_cents), 0),
		       COALESCE(SUM(CASE WHEN pm.is_cash = 1 THEN p.amount_cents ELSE 0 END), 0),
		       COALESCE(SUM(CASE WHEN p.method = 'card' THEN p.amount_cents ELSE 0 END), 0),
		       COALESCE(SUM(CASE WHEN pm.is_cash = 0 AND p.method <> 'card' THEN p.amount_cents ELSE 0 END), 0)
		FROM sales sa
		LEFT JOIN payments p ON p.sale_id = sa.id
		LEFT JOIN payment_methods pm ON pm.code = p.method
		WHERE sa.shift_id = ? AND sa.status IN ('completed', 'refunded', 'partial_refund')`,
		sh.ID).Scan(&count, &total, &cash, &card, &other)
	if err != nil {
		return sh, wrap("shift sales totals", err)
	}

	// SUM over the join multiplies the sale total by its payment count, so read
	// the basket total separately. Change given back leaves the drawer, so it
	// comes off the cash taken.
	var saleTotal, changeGiven int64
	err = s.db.QueryRowContext(ctx, `
		SELECT COALESCE(SUM(total_cents), 0), COALESCE(SUM(change_cents), 0) FROM sales
		WHERE shift_id = ? AND status IN ('completed', 'refunded', 'partial_refund')`,
		sh.ID).Scan(&saleTotal, &changeGiven)
	if err != nil {
		return sh, wrap("shift basket total", err)
	}
	cash -= changeGiven

	var refunds, refundsCash int64
	err = s.db.QueryRowContext(ctx, `
		SELECT COALESCE(SUM(total_cents), 0),
		       COALESCE(SUM(CASE WHEN method = 'cash' THEN total_cents ELSE 0 END), 0)
		FROM refunds WHERE shift_id = ?`, sh.ID).Scan(&refunds, &refundsCash)
	if err != nil {
		return sh, wrap("shift refund totals", err)
	}

	var cashIn, cashOut int64
	err = s.db.QueryRowContext(ctx, `
		SELECT COALESCE(SUM(CASE WHEN kind = 'in' THEN amount_cents ELSE 0 END), 0),
		       COALESCE(SUM(CASE WHEN kind IN ('out', 'drop') THEN amount_cents ELSE 0 END), 0)
		FROM cash_movements WHERE shift_id = ?`, sh.ID).Scan(&cashIn, &cashOut)
	if err != nil {
		return sh, wrap("shift cash movements", err)
	}

	sh.SaleCount = count
	sh.SalesTotal = money.Amount(saleTotal)
	sh.CashSales = money.Amount(cash)
	sh.CardSales = money.Amount(card)
	sh.OtherSales = money.Amount(other)
	sh.Refunds = money.Amount(refunds)
	sh.RefundsCash = money.Amount(refundsCash)
	sh.CashIn = money.Amount(cashIn)
	sh.CashOut = money.Amount(cashOut)

	if sh.Status == "open" {
		sh.ExpectedCash = sh.OpeningFloat + sh.CashSales + sh.CashIn - sh.CashOut - sh.RefundsCash
	}
	return sh, nil
}

// CloseShift ends a drawer session, recording the counted cash and variance.
func (s *Store) CloseShift(ctx context.Context, shiftID int64, counted money.Amount, notes string) (models.Shift, error) {
	sh, err := s.Shift(ctx, shiftID)
	if err != nil {
		return models.Shift{}, err
	}
	if sh.Status != "open" {
		return models.Shift{}, fmt.Errorf("close shift: %w: this shift is already closed", ErrConflict)
	}
	expected := sh.ExpectedCash
	over := counted - expected

	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `
			UPDATE shifts
			SET closed_at = ?, counted_cash_cents = ?, expected_cash_cents = ?, over_short_cents = ?,
			    status = 'closed', notes = ?
			WHERE id = ?`,
			nowString(), int64(counted), int64(expected), int64(over), notes, shiftID); err != nil {
			return wrap("close shift", err)
		}
		// Book the variance so the ledger's cash agrees with the physical count.
		return s.postShiftVariance(ctx, tx, shiftID, over, sh.UserID)
	})
	if err != nil {
		return models.Shift{}, err
	}
	return s.Shift(ctx, shiftID)
}

// RecordCash logs a paid-in, paid-out, or safe-drop against a shift.
func (s *Store) RecordCash(ctx context.Context, shiftID, userID int64, kind string, amount money.Amount, reason string) error {
	if amount <= 0 {
		return fmt.Errorf("record cash: %w: amount must be greater than zero", ErrConflict)
	}
	switch kind {
	case "in", "out", "drop":
	default:
		return fmt.Errorf("record cash: %w: unknown movement %q", ErrConflict, kind)
	}
	return s.db.Tx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `
			INSERT INTO cash_movements (shift_id, user_id, kind, amount_cents, reason, created_at)
			VALUES (?, ?, ?, ?, ?, ?)`, shiftID, userID, kind, int64(amount), reason, nowString())
		if err != nil {
			return wrap("record cash", err)
		}
		movementID, _ := res.LastInsertId()
		return s.postCashMovement(ctx, tx, movementID, kind, amount, reason, userID)
	})
}

// CashMovements lists drawer movements for a shift.
func (s *Store) CashMovements(ctx context.Context, shiftID int64) ([]models.CashMovement, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT m.id, m.shift_id, m.user_id, COALESCE(u.name, ''), m.kind, m.amount_cents, m.reason, m.created_at
		FROM cash_movements m
		LEFT JOIN users u ON u.id = m.user_id
		WHERE m.shift_id = ? ORDER BY m.id DESC`, shiftID)
	if err != nil {
		return nil, wrap("list cash movements", err)
	}
	defer rows.Close()

	var out []models.CashMovement
	for rows.Next() {
		var (
			m         models.CashMovement
			amount    int64
			createdAt string
		)
		if err := rows.Scan(&m.ID, &m.ShiftID, &m.UserID, &m.UserName, &m.Kind, &amount, &m.Reason, &createdAt); err != nil {
			return nil, wrap("scan cash movement", err)
		}
		m.Amount = money.Amount(amount)
		m.CreatedAt = parseTime(createdAt)
		out = append(out, m)
	}
	return out, wrap("iterate cash movements", rows.Err())
}
