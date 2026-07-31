package store

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/channyeintun/pos/internal/models"
	"github.com/channyeintun/pos/internal/money"
)

// The posting rules. Each shop operation becomes one balanced journal entry,
// written in the same database transaction as the operation itself — so the
// books and the till can never disagree about whether something happened.

// postSale books a completed sale.
//
//	Dr  tender accounts      what the customer actually handed over
//	Dr  sales discounts      what we gave away, kept visible rather than netted
//	Cr  sales revenue        the goods, before tax, at full price
//	Cr  sales tax payable    the tax we now owe the tax office
//	Dr  cost of goods sold   what those goods cost us
//	Cr  inventory            and off the shelf they come
func (s *Store) postSale(ctx context.Context, tx *sql.Tx, saleID, userID int64) error {
	var (
		receiptNo                  string
		total, tax, discount, cost int64
		change                     int64
		completedAt                sql.NullString
		createdAt                  string
	)
	err := tx.QueryRowContext(ctx, `
		SELECT receipt_no, total_cents, tax_cents, discount_cents, cost_cents, change_cents,
		       completed_at, created_at
		FROM sales WHERE id = ?`, saleID).
		Scan(&receiptNo, &total, &tax, &discount, &cost, &change, &completedAt, &createdAt)
	if err != nil {
		return wrap("load sale to post", err)
	}

	occurred := parseTime(createdAt)
	if completedAt.Valid {
		occurred = parseTime(completedAt.String)
	}

	tenders, err := s.tenderAccounts(ctx, tx, saleID)
	if err != nil {
		return err
	}

	lines := make([]Posting, 0, len(tenders)+5)
	var tendered money.Amount
	for _, t := range tenders {
		amount := t.amount
		if t.isCash {
			// Change comes back out of the drawer, so only the net stayed.
			amount -= money.Amount(change)
			change = 0
		}
		if amount == 0 {
			continue
		}
		tendered += amount
		lines = append(lines, Dr(t.code, amount, t.method))
	}
	if tendered != money.Amount(total) {
		return fmt.Errorf("post sale %s: %w: tenders net to %s but the sale is %s",
			receiptNo, ErrConflict, tendered, money.Amount(total))
	}

	// Revenue at full price: what we would have taken without the discount.
	revenue := money.Amount(total - tax + discount)
	lines = append(lines,
		Dr(models.AcctSalesDiscount, money.Amount(discount), "discount given"),
		Cr(models.AcctSalesRevenue, revenue, "goods sold"),
		Cr(models.AcctTaxPayable, money.Amount(tax), "sales tax"),
		Dr(models.AcctCOGS, money.Amount(cost), "cost of goods sold"),
		Cr(models.AcctInventory, money.Amount(cost), "stock sold"),
	)

	_, err = s.Post(ctx, tx, JournalDraft{
		OccurredAt: occurred,
		SourceType: models.SourceSale,
		SourceID:   saleID,
		Memo:       "Sale " + receiptNo,
		UserID:     userID,
		Lines:      lines,
	})
	return err
}

type tenderAccount struct {
	method string
	code   string
	amount money.Amount
	isCash bool
}

// tenderAccounts collects a sale's payments against the ledger accounts they
// land in, merging repeats of the same method.
func (s *Store) tenderAccounts(ctx context.Context, tx *sql.Tx, saleID int64) ([]tenderAccount, error) {
	rows, err := tx.QueryContext(ctx, `
		SELECT p.method, p.amount_cents, COALESCE(pm.account_code, ?), COALESCE(pm.is_cash, 0)
		FROM payments p
		LEFT JOIN payment_methods pm ON pm.code = p.method
		WHERE p.sale_id = ?
		ORDER BY pm.is_cash DESC, p.id`, models.AcctOtherTender, saleID)
	if err != nil {
		return nil, wrap("load tenders to post", err)
	}
	defer rows.Close()

	var out []tenderAccount
	index := map[string]int{}
	for rows.Next() {
		var (
			method string
			amount int64
			code   string
			cash   int
		)
		if err := rows.Scan(&method, &amount, &code, &cash); err != nil {
			return nil, wrap("scan tender", err)
		}
		if i, ok := index[code]; ok {
			out[i].amount += money.Amount(amount)
			continue
		}
		index[code] = len(out)
		out = append(out, tenderAccount{
			method: method, code: code, amount: money.Amount(amount), isCash: cash == 1,
		})
	}
	return out, wrap("iterate tenders", rows.Err())
}

// postRefund books money going back to a customer: revenue and tax come off,
// and if the goods came back with them, so does the cost.
func (s *Store) postRefund(ctx context.Context, tx *sql.Tx, refundID, userID int64) error {
	var (
		saleID           int64
		receiptNo        string
		total, tax, cost int64
		method           string
		restock          int
		createdAt        string
	)
	err := tx.QueryRowContext(ctx, `
		SELECT r.sale_id, s.receipt_no, r.total_cents, r.tax_cents, r.cost_cents, r.method,
		       r.restock, r.created_at
		FROM refunds r JOIN sales s ON s.id = r.sale_id
		WHERE r.id = ?`, refundID).
		Scan(&saleID, &receiptNo, &total, &tax, &cost, &method, &restock, &createdAt)
	if err != nil {
		return wrap("load refund to post", err)
	}

	code, err := s.tenderAccountCode(ctx, tx, method)
	if err != nil {
		return err
	}

	lines := []Posting{
		Cr(code, money.Amount(total), "refunded to customer"),
		Dr(models.AcctSalesRevenue, money.Amount(total-tax), "goods returned"),
		Dr(models.AcctTaxPayable, money.Amount(tax), "tax refunded"),
	}
	if restock == 1 && cost != 0 {
		lines = append(lines,
			Dr(models.AcctInventory, money.Amount(cost), "stock returned"),
			Cr(models.AcctCOGS, money.Amount(cost), "cost reversed"),
		)
	}

	_, err = s.Post(ctx, tx, JournalDraft{
		OccurredAt: parseTime(createdAt),
		SourceType: models.SourceRefund,
		SourceID:   refundID,
		Memo:       "Refund on " + receiptNo,
		UserID:     userID,
		Lines:      lines,
	})
	return err
}

// tenderAccountCode resolves which ledger account a payment method lands in.
func (s *Store) tenderAccountCode(ctx context.Context, tx *sql.Tx, method string) (string, error) {
	var code string
	err := tx.QueryRowContext(ctx,
		`SELECT COALESCE(account_code, ?) FROM payment_methods WHERE code = ?`,
		models.AcctOtherTender, method).Scan(&code)
	if err == sql.ErrNoRows {
		return models.AcctOtherTender, nil
	}
	if err != nil {
		return "", wrap("resolve tender account", err)
	}
	if code == "" {
		return models.AcctOtherTender, nil
	}
	return code, nil
}

// postStockValue books a change in what the shelves are worth against the
// reason it changed: waste to the write-off account, a count difference to
// stock adjustments, opening stock to the owner's capital.
func (s *Store) postStockValue(ctx context.Context, tx *sql.Tx, kind string, value money.Amount, occurredAt time.Time, memo string, refType string, refID, userID int64) error {
	if value == 0 {
		return nil
	}

	var counter, sourceType string
	switch kind {
	case models.MoveWaste:
		counter, sourceType = models.AcctWaste, models.SourceWaste
	case models.MoveCount:
		counter, sourceType = models.AcctStockAdjust, models.SourceStockCount
	case models.MoveReceive:
		if refType == "opening" {
			counter, sourceType = models.AcctOwnerCapital, models.SourceOpening
		} else {
			// Stock booked in by hand is owed to someone, but there is no
			// invoice behind it yet. Crediting payables here would make that
			// account disagree with the invoices it is supposed to summarise,
			// so it waits in goods-received-not-invoiced until one arrives.
			counter, sourceType = models.AcctGRNI, models.SourceGoodsReceipt
		}
	default:
		counter, sourceType = models.AcctStockAdjust, models.SourceStockAdjust
	}

	var lines []Posting
	if value > 0 {
		lines = []Posting{
			Dr(models.AcctInventory, value, memo),
			Cr(counter, value, memo),
		}
	} else {
		lines = []Posting{
			Dr(counter, -value, memo),
			Cr(models.AcctInventory, -value, memo),
		}
	}

	_, err := s.Post(ctx, tx, JournalDraft{
		OccurredAt: occurredAt,
		SourceType: sourceType,
		SourceID:   refID,
		Memo:       memo,
		UserID:     userID,
		Lines:      lines,
	})
	return err
}

// postCashMovement books cash moving between the drawer and the safe.
func (s *Store) postCashMovement(ctx context.Context, tx *sql.Tx, movementID int64, kind string, amount money.Amount, reason string, userID int64) error {
	if amount <= 0 {
		return nil
	}
	memo := reason
	if memo == "" {
		memo = "Drawer " + kind
	}

	var lines []Posting
	switch kind {
	case "in":
		lines = []Posting{
			Dr(models.AcctCashDrawer, amount, memo),
			Cr(models.AcctCashFloat, amount, memo),
		}
	default: // out, drop
		lines = []Posting{
			Dr(models.AcctCashFloat, amount, memo),
			Cr(models.AcctCashDrawer, amount, memo),
		}
	}

	_, err := s.Post(ctx, tx, JournalDraft{
		OccurredAt: time.Now(),
		SourceType: models.SourceCashMovement,
		SourceID:   movementID,
		Memo:       memo,
		UserID:     userID,
		Lines:      lines,
	})
	return err
}

// postShiftVariance books the difference between what the drawer should hold
// and what was counted, so the ledger's cash agrees with the physical cash.
func (s *Store) postShiftVariance(ctx context.Context, tx *sql.Tx, shiftID int64, overShort money.Amount, userID int64) error {
	if overShort == 0 {
		return nil
	}
	memo := fmt.Sprintf("Drawer variance on shift %d", shiftID)

	var lines []Posting
	if overShort < 0 {
		// Short: less cash than the books say, and the shortfall is a cost.
		lines = []Posting{
			Dr(models.AcctCashOverShort, -overShort, memo),
			Cr(models.AcctCashDrawer, -overShort, memo),
		}
	} else {
		lines = []Posting{
			Dr(models.AcctCashDrawer, overShort, memo),
			Cr(models.AcctCashOverShort, overShort, memo),
		}
	}

	_, err := s.Post(ctx, tx, JournalDraft{
		OccurredAt: time.Now(),
		SourceType: models.SourceShiftClose,
		SourceID:   shiftID,
		Memo:       memo,
		UserID:     userID,
		Lines:      lines,
	})
	return err
}

// postGoodsReceipt books stock arriving against a supplier invoice.
func (s *Store) postGoodsReceipt(ctx context.Context, tx *sql.Tx, poID, invoiceID int64, value money.Amount, occurredAt time.Time, memo string, userID int64) error {
	if value == 0 {
		return nil
	}
	_, err := s.Post(ctx, tx, JournalDraft{
		OccurredAt: occurredAt,
		SourceType: models.SourceGoodsReceipt,
		SourceID:   poID,
		Memo:       memo,
		UserID:     userID,
		Lines: []Posting{
			Dr(models.AcctInventory, value, "stock received"),
			Cr(models.AcctPayable, value, "owed to supplier"),
		},
	})
	return err
}

// postSupplierPayment books money leaving to settle a supplier invoice.
func (s *Store) postSupplierPayment(ctx context.Context, tx *sql.Tx, paymentID int64, amount money.Amount, method string, occurredAt time.Time, memo string, userID int64) error {
	code, err := s.tenderAccountCode(ctx, tx, method)
	if err != nil {
		return err
	}
	// Paying a supplier in cash comes out of the safe, not the till drawer.
	if code == models.AcctCashDrawer {
		code = models.AcctCashFloat
	}

	_, err = s.Post(ctx, tx, JournalDraft{
		OccurredAt: occurredAt,
		SourceType: models.SourceSupplierPayment,
		SourceID:   paymentID,
		Memo:       memo,
		UserID:     userID,
		Lines: []Posting{
			Dr(models.AcctPayable, amount, "supplier paid"),
			Cr(code, amount, memo),
		},
	})
	return err
}

// postExpense books an operating cost against its expense account.
func (s *Store) postExpense(ctx context.Context, tx *sql.Tx, expenseID int64, accountCode string, amount, tax money.Amount, method string, occurredAt time.Time, memo string, userID int64) error {
	code, err := s.tenderAccountCode(ctx, tx, method)
	if err != nil {
		return err
	}
	if code == models.AcctCashDrawer {
		code = models.AcctCashFloat
	}
	if method == "credit" {
		code = models.AcctPayable // on account, to be paid later
	}

	lines := []Posting{
		Dr(accountCode, amount-tax, memo),
		Cr(code, amount, memo),
	}
	if tax != 0 {
		// Tax paid on a purchase offsets tax collected on sales.
		lines = append(lines, Dr(models.AcctTaxPayable, tax, "tax on purchase"))
	}

	_, err = s.Post(ctx, tx, JournalDraft{
		OccurredAt: occurredAt,
		SourceType: models.SourceExpense,
		SourceID:   expenseID,
		Memo:       memo,
		UserID:     userID,
		Lines:      lines,
	})
	return err
}
