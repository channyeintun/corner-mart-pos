package store

import (
	"context"
	"database/sql"
	"math"
	"time"

	"github.com/channyeintun/pos/internal/models"
	"github.com/channyeintun/pos/internal/money"
)

// LedgerNeedsBackfill reports whether there is trading history with no books
// behind it — the state a shop is in the moment it turns accounting on.
func (s *Store) LedgerNeedsBackfill(ctx context.Context) (bool, error) {
	var entries, sales int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM journal_entries`).Scan(&entries); err != nil {
		return false, wrap("count journal entries", err)
	}
	if entries > 0 {
		return false, nil
	}
	if err := s.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM sales WHERE status <> 'held'`).Scan(&sales); err != nil {
		return false, wrap("count sales", err)
	}
	return sales > 0, nil
}

// BackfillLedger replays existing trading into the books.
//
// It reads only from records that already exist — stock movements, sales,
// refunds — and posts what each of them would have posted had the ledger been
// there at the time, dated to when it actually happened. Nothing is invented:
// every figure comes from a record the shop already had.
func (s *Store) BackfillLedger(ctx context.Context, userID int64) (int, error) {
	var posted int

	err := s.db.Tx(ctx, func(tx *sql.Tx) error {
		if err := s.backfillStock(ctx, tx, userID, &posted); err != nil {
			return err
		}
		if err := s.backfillSales(ctx, tx, userID, &posted); err != nil {
			return err
		}
		return s.backfillRefunds(ctx, tx, userID, &posted)
	})
	return posted, err
}

// backfillStock replays every stock movement that changed what the shelves are
// worth for a reason other than a sale.
func (s *Store) backfillStock(ctx context.Context, tx *sql.Tx, userID int64, posted *int) error {
	rows, err := tx.QueryContext(ctx, `
		SELECT m.id, m.product_id, m.kind, m.qty_delta,
		       COALESCE(NULLIF(m.unit_cost_cents, 0), p.cost_cents), m.ref_type, COALESCE(m.ref_id, 0),
		       m.note, COALESCE(m.user_id, 0), m.created_at
		FROM stock_movements m
		JOIN products p ON p.id = m.product_id
		WHERE m.kind IN ('receive', 'waste', 'count', 'adjust')
		ORDER BY m.created_at, m.id`)
	if err != nil {
		return wrap("read stock movements to backfill", err)
	}

	type movement struct {
		kind    string
		qty     float64
		cost    int64
		refType string
		refID   int64
		note    string
		user    int64
		at      time.Time
	}
	var moves []movement
	for rows.Next() {
		var (
			id, productID int64
			m             movement
			createdAt     string
		)
		if err := rows.Scan(&id, &productID, &m.kind, &m.qty, &m.cost, &m.refType,
			&m.refID, &m.note, &m.user, &createdAt); err != nil {
			rows.Close()
			return wrap("scan stock movement to backfill", err)
		}
		m.at = parseTime(createdAt)
		moves = append(moves, m)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return wrap("iterate stock movements to backfill", err)
	}

	for _, m := range moves {
		value := money.Amount(m.cost).Mul(m.qty)
		if value == 0 {
			continue
		}
		user := m.user
		if user == 0 {
			user = userID
		}
		memo := m.note
		if memo == "" {
			memo = "Stock " + m.kind
		}
		if err := s.postStockValue(ctx, tx, m.kind, value, m.at, memo, m.refType, m.refID, user); err != nil {
			return err
		}
		*posted++
	}
	return nil
}

// backfillSales replays completed sales, and for anything that was voided,
// follows the sale with the reversal that voiding it would have posted.
func (s *Store) backfillSales(ctx context.Context, tx *sql.Tx, userID int64, posted *int) error {
	rows, err := tx.QueryContext(ctx, `
		SELECT id, status, user_id FROM sales
		WHERE status <> 'held'
		ORDER BY COALESCE(completed_at, created_at), id`)
	if err != nil {
		return wrap("read sales to backfill", err)
	}
	type saleRef struct {
		id     int64
		status string
		user   int64
	}
	var sales []saleRef
	for rows.Next() {
		var sr saleRef
		if err := rows.Scan(&sr.id, &sr.status, &sr.user); err != nil {
			rows.Close()
			return wrap("scan sale to backfill", err)
		}
		sales = append(sales, sr)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return wrap("iterate sales to backfill", err)
	}

	for _, sr := range sales {
		user := sr.user
		if user == 0 {
			user = userID
		}
		if err := s.postSale(ctx, tx, sr.id, user); err != nil {
			return err
		}
		*posted++

		if sr.status == models.SaleVoided {
			var voidedAt sql.NullString
			tx.QueryRowContext(ctx, `SELECT voided_at FROM sales WHERE id = ?`, sr.id).Scan(&voidedAt)
			at := time.Now()
			if voidedAt.Valid {
				at = parseTime(voidedAt.String)
			}
			if err := s.ReverseBySource(ctx, tx, models.SourceSale, sr.id, at, "Void", user); err != nil {
				return err
			}
			*posted++
		}
	}
	return nil
}

// backfillRefunds recomputes each refund's tax and cost split from its lines,
// then posts it. Refunds recorded before the ledger existed never captured
// that split, and it can only be derived from the sale lines behind them.
func (s *Store) backfillRefunds(ctx context.Context, tx *sql.Tx, userID int64, posted *int) error {
	rows, err := tx.QueryContext(ctx, `
		SELECT id, COALESCE(user_id, 0), restock FROM refunds ORDER BY created_at, id`)
	if err != nil {
		return wrap("read refunds to backfill", err)
	}
	type refundRef struct {
		id      int64
		user    int64
		restock int
	}
	var refunds []refundRef
	for rows.Next() {
		var r refundRef
		if err := rows.Scan(&r.id, &r.user, &r.restock); err != nil {
			rows.Close()
			return wrap("scan refund to backfill", err)
		}
		refunds = append(refunds, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return wrap("iterate refunds to backfill", err)
	}

	for _, r := range refunds {
		var tax, cost float64
		err := tx.QueryRowContext(ctx, `
			SELECT COALESCE(SUM(si.tax_cents * ri.qty / NULLIF(si.qty, 0)), 0),
			       COALESCE(SUM(si.unit_cost_cents * ri.qty), 0)
			FROM refund_items ri
			JOIN sale_items si ON si.id = ri.sale_item_id
			WHERE ri.refund_id = ?`, r.id).Scan(&tax, &cost)
		if err != nil {
			return wrap("split refund to backfill", err)
		}
		if r.restock == 0 {
			cost = 0
		}
		if _, err := tx.ExecContext(ctx,
			`UPDATE refunds SET tax_cents = ?, cost_cents = ? WHERE id = ?`,
			int64(math.Round(tax)), int64(math.Round(cost)), r.id); err != nil {
			return wrap("store refund split", err)
		}

		user := r.user
		if user == 0 {
			user = userID
		}
		if err := s.postRefund(ctx, tx, r.id, user); err != nil {
			return err
		}
		*posted++
	}
	return nil
}
