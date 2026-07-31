package store

import (
	"context"
	"database/sql"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/channyeintun/pos/internal/models"
	"github.com/channyeintun/pos/internal/money"
)

// defaultPaymentTermDays is how long a supplier normally gives us to pay.
const defaultPaymentTermDays = 30

// raiseSupplierInvoice records a debt created by goods arriving. Receiving the
// same order twice raises a second invoice, which is correct: each delivery is
// separately payable.
func (s *Store) raiseSupplierInvoice(ctx context.Context, tx *sql.Tx, supplierID, poID int64, total money.Amount, reference string) (int64, error) {
	if total == 0 {
		return 0, nil
	}
	seq, err := nextCounter(ctx, tx, "supplier_invoice")
	if err != nil {
		return 0, err
	}
	now := time.Now()
	due := now.AddDate(0, 0, defaultPaymentTermDays)

	res, err := tx.ExecContext(ctx, `
		INSERT INTO supplier_invoices (invoice_no, supplier_id, po_id, issued_on, due_on,
			total_cents, paid_cents, status, reference, created_at)
		VALUES (?, ?, ?, ?, ?, ?, 0, 'open', ?, ?)`,
		fmt.Sprintf("SI-%05d", seq), supplierID, idArg(poID),
		now.Format("2006-01-02"), due.Format("2006-01-02"),
		int64(total), reference, nowString())
	if err != nil {
		return 0, wrap("raise supplier invoice", err)
	}
	id, _ := res.LastInsertId()
	return id, nil
}

// CreateSupplierInvoice records a bill that did not come through a purchase
// order — a delivery note typed in by hand, say.
func (s *Store) CreateSupplierInvoice(ctx context.Context, supplierID int64, total money.Amount, issuedOn, dueOn time.Time, reference, notes string, userID int64) (models.SupplierInvoice, error) {
	if supplierID == 0 {
		return models.SupplierInvoice{}, fmt.Errorf("create invoice: %w: choose a supplier", ErrConflict)
	}
	if total <= 0 {
		return models.SupplierInvoice{}, fmt.Errorf("create invoice: %w: enter an amount", ErrConflict)
	}

	var id int64
	err := s.db.Tx(ctx, func(tx *sql.Tx) error {
		seq, err := nextCounter(ctx, tx, "supplier_invoice")
		if err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx, `
			INSERT INTO supplier_invoices (invoice_no, supplier_id, issued_on, due_on,
				total_cents, paid_cents, status, reference, notes, created_at)
			VALUES (?, ?, ?, ?, ?, 0, 'open', ?, ?, ?)`,
			fmt.Sprintf("SI-%05d", seq), supplierID,
			issuedOn.Format("2006-01-02"), dueOn.Format("2006-01-02"),
			int64(total), reference, notes, nowString())
		if err != nil {
			return wrap("create supplier invoice", err)
		}
		id, _ = res.LastInsertId()

		// A bill with no goods behind it is an expense the shop has taken on.
		_, err = s.Post(ctx, tx, JournalDraft{
			OccurredAt: issuedOn,
			SourceType: models.SourceGoodsReceipt,
			SourceID:   id,
			Memo:       "Supplier invoice " + reference,
			UserID:     userID,
			Lines: []Posting{
				Dr(models.AcctInventory, total, "goods invoiced"),
				Cr(models.AcctPayable, total, "owed to supplier"),
			},
		})
		return err
	})
	if err != nil {
		return models.SupplierInvoice{}, err
	}
	return s.SupplierInvoice(ctx, id)
}

// PaySupplierInvoice settles all or part of an invoice.
func (s *Store) PaySupplierInvoice(ctx context.Context, invoiceID int64, amount money.Amount, method, reference string, paidOn time.Time, userID int64) error {
	if amount <= 0 {
		return fmt.Errorf("pay invoice: %w: enter an amount", ErrConflict)
	}

	return s.db.Tx(ctx, func(tx *sql.Tx) error {
		var (
			supplierID  int64
			invoiceNo   string
			total, paid int64
			status      string
		)
		err := tx.QueryRowContext(ctx, `
			SELECT supplier_id, invoice_no, total_cents, paid_cents, status
			FROM supplier_invoices WHERE id = ?`, invoiceID).
			Scan(&supplierID, &invoiceNo, &total, &paid, &status)
		if err != nil {
			return wrap("load invoice to pay", err)
		}
		if status == "paid" {
			return fmt.Errorf("pay invoice: %w: %s is already settled", ErrConflict, invoiceNo)
		}
		if status == "cancelled" {
			return fmt.Errorf("pay invoice: %w: %s was cancelled", ErrConflict, invoiceNo)
		}
		outstanding := money.Amount(total - paid)
		if amount > outstanding {
			return fmt.Errorf("pay invoice: %w: only %s is outstanding on %s",
				ErrConflict, outstanding, invoiceNo)
		}

		res, err := tx.ExecContext(ctx, `
			INSERT INTO supplier_payments (invoice_id, supplier_id, amount_cents, paid_on, method,
				reference, user_id, created_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
			invoiceID, supplierID, int64(amount), paidOn.Format("2006-01-02"), method,
			reference, idArg(userID), nowString())
		if err != nil {
			return wrap("record supplier payment", err)
		}
		paymentID, _ := res.LastInsertId()

		newPaid := paid + int64(amount)
		newStatus := "part_paid"
		if newPaid >= total {
			newStatus = "paid"
		}
		if _, err := tx.ExecContext(ctx,
			`UPDATE supplier_invoices SET paid_cents = ?, status = ? WHERE id = ?`,
			newPaid, newStatus, invoiceID); err != nil {
			return wrap("update invoice payment", err)
		}

		return s.postSupplierPayment(ctx, tx, paymentID, amount, method, paidOn,
			"Paid "+invoiceNo, userID)
	})
}

// CancelSupplierInvoice writes off a bill that will not be paid, reversing the
// posting that created it.
func (s *Store) CancelSupplierInvoice(ctx context.Context, invoiceID, userID int64, reason string) error {
	return s.db.Tx(ctx, func(tx *sql.Tx) error {
		var (
			invoiceNo string
			paid      int64
			status    string
		)
		err := tx.QueryRowContext(ctx,
			`SELECT invoice_no, paid_cents, status FROM supplier_invoices WHERE id = ?`, invoiceID).
			Scan(&invoiceNo, &paid, &status)
		if err != nil {
			return wrap("load invoice to cancel", err)
		}
		if paid > 0 {
			return fmt.Errorf("cancel invoice: %w: %s has payments against it", ErrConflict, invoiceNo)
		}
		if status == "cancelled" {
			return nil
		}
		if _, err := tx.ExecContext(ctx,
			`UPDATE supplier_invoices SET status = 'cancelled', notes = ? WHERE id = ?`,
			reason, invoiceID); err != nil {
			return wrap("cancel invoice", err)
		}
		return s.ReverseBySource(ctx, tx, models.SourceGoodsReceipt, invoiceID, time.Now(),
			"Cancelled "+invoiceNo+": "+reason, userID)
	})
}

// SupplierPayments lists money paid out, newest first.
func (s *Store) SupplierPayments(ctx context.Context, invoiceID int64, limit int) ([]models.SupplierPayment, error) {
	where := ""
	var args []any
	if invoiceID > 0 {
		where = " WHERE p.invoice_id = ?"
		args = append(args, invoiceID)
	}
	if limit <= 0 {
		limit = 100
	}

	rows, err := s.db.QueryContext(ctx, `
		SELECT p.id, p.invoice_id, i.invoice_no, p.supplier_id, p.amount_cents, p.paid_on,
		       p.method, p.reference, COALESCE(p.user_id, 0), COALESCE(u.name, ''), p.created_at
		FROM supplier_payments p
		JOIN supplier_invoices i ON i.id = p.invoice_id
		LEFT JOIN users u ON u.id = p.user_id`+where+`
		ORDER BY p.id DESC LIMIT `+strconv.Itoa(limit), args...)
	if err != nil {
		return nil, wrap("list supplier payments", err)
	}
	defer rows.Close()

	var out []models.SupplierPayment
	for rows.Next() {
		var (
			p                 models.SupplierPayment
			amount            int64
			paidOn, createdAt string
		)
		if err := rows.Scan(&p.ID, &p.InvoiceID, &p.InvoiceNo, &p.SupplierID, &amount, &paidOn,
			&p.Method, &p.Reference, &p.UserID, &p.UserName, &createdAt); err != nil {
			return nil, wrap("scan supplier payment", err)
		}
		p.Amount = money.Amount(amount)
		p.PaidOn = parseTime(paidOn)
		p.CreatedAt = parseTime(createdAt)
		out = append(out, p)
	}
	return out, wrap("iterate supplier payments", rows.Err())
}

// --- expenses ---------------------------------------------------------------

// RecordExpense books an operating cost and its payment.
func (s *Store) RecordExpense(ctx context.Context, e models.Expense) (int64, error) {
	if e.Amount <= 0 {
		return 0, fmt.Errorf("record expense: %w: enter an amount", ErrConflict)
	}
	if e.AccountID == 0 {
		return 0, fmt.Errorf("record expense: %w: choose which cost this is", ErrConflict)
	}
	if e.Tax > e.Amount {
		return 0, fmt.Errorf("record expense: %w: the tax cannot exceed the total", ErrConflict)
	}
	if e.SpentOn.IsZero() {
		e.SpentOn = time.Now()
	}

	var id int64
	err := s.db.Tx(ctx, func(tx *sql.Tx) error {
		var code, accountType string
		if err := tx.QueryRowContext(ctx,
			`SELECT code, type FROM accounts WHERE id = ?`, e.AccountID).Scan(&code, &accountType); err != nil {
			return wrap("load expense account", err)
		}
		if accountType != models.AccountExpense {
			return fmt.Errorf("record expense: %w: %s is not an expense account", ErrConflict, code)
		}

		res, err := tx.ExecContext(ctx, `
			INSERT INTO expenses (reference, account_id, supplier_id, spent_on, amount_cents,
				tax_cents, method, memo, user_id, created_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			e.Reference, e.AccountID, idArg(e.SupplierID), e.SpentOn.Format("2006-01-02"),
			int64(e.Amount), int64(e.Tax), e.Method, e.Memo, idArg(e.UserID), nowString())
		if err != nil {
			return wrap("record expense", err)
		}
		id, _ = res.LastInsertId()

		memo := e.Memo
		if memo == "" {
			memo = "Expense"
		}
		return s.postExpense(ctx, tx, id, code, e.Amount, e.Tax, e.Method, e.SpentOn, memo, e.UserID)
	})
	return id, err
}

// Expenses lists operating costs in a window.
func (s *Store) Expenses(ctx context.Context, from, to time.Time, accountID int64, limit int) ([]models.Expense, error) {
	clauses := []string{"e.spent_on >= ?", "e.spent_on <= ?"}
	args := []any{from.Format("2006-01-02"), to.Format("2006-01-02")}
	if accountID > 0 {
		clauses = append(clauses, "e.account_id = ?")
		args = append(args, accountID)
	}
	if limit <= 0 {
		limit = 200
	}

	rows, err := s.db.QueryContext(ctx, `
		SELECT e.id, e.reference, e.account_id, a.code, a.name, COALESCE(e.supplier_id, 0),
		       COALESCE(s.name, ''), e.spent_on, e.amount_cents, e.tax_cents, e.method, e.memo,
		       COALESCE(e.user_id, 0), COALESCE(u.name, ''), e.created_at
		FROM expenses e
		JOIN accounts a ON a.id = e.account_id
		LEFT JOIN suppliers s ON s.id = e.supplier_id
		LEFT JOIN users u ON u.id = e.user_id
		WHERE `+strings.Join(clauses, " AND ")+`
		ORDER BY e.spent_on DESC, e.id DESC LIMIT `+strconv.Itoa(limit), args...)
	if err != nil {
		return nil, wrap("list expenses", err)
	}
	defer rows.Close()

	var out []models.Expense
	for rows.Next() {
		var (
			e                  models.Expense
			amount, tax        int64
			spentOn, createdAt string
		)
		if err := rows.Scan(&e.ID, &e.Reference, &e.AccountID, &e.AccountCode, &e.AccountName,
			&e.SupplierID, &e.SupplierName, &spentOn, &amount, &tax, &e.Method, &e.Memo,
			&e.UserID, &e.UserName, &createdAt); err != nil {
			return nil, wrap("scan expense", err)
		}
		e.Amount = money.Amount(amount)
		e.Tax = money.Amount(tax)
		e.SpentOn = parseTime(spentOn)
		e.CreatedAt = parseTime(createdAt)
		out = append(out, e)
	}
	return out, wrap("iterate expenses", rows.Err())
}

// ExpenseTotal sums operating costs in a window.
func (s *Store) ExpenseTotal(ctx context.Context, from, to time.Time) (money.Amount, error) {
	var total int64
	err := s.db.QueryRowContext(ctx,
		`SELECT COALESCE(SUM(amount_cents), 0) FROM expenses WHERE spent_on >= ? AND spent_on <= ?`,
		from.Format("2006-01-02"), to.Format("2006-01-02")).Scan(&total)
	return money.Amount(total), wrap("sum expenses", err)
}

// ExpenseAccounts lists the accounts an expense can be booked against.
func (s *Store) ExpenseAccounts(ctx context.Context) ([]models.Account, error) {
	all, err := s.Accounts(ctx, nil, nil, false)
	if err != nil {
		return nil, err
	}
	var out []models.Account
	for _, a := range all {
		// Cost of sales, waste, and stock adjustments are posted by the system
		// from stock movements; offering them here would double-count.
		if a.Type == models.AccountExpense && !isCostOfSales(a.Code) {
			out = append(out, a)
		}
	}
	return out, nil
}

// PayablesOwed is what the shop owes its suppliers right now.
type PayablesOwed struct {
	Total        money.Amount // outstanding across every unpaid invoice
	Overdue      money.Amount // the part of it past its due date
	Count        int
	OverdueCount int
}

// OutstandingPayables totals supplier debt in SQL.
//
// Summing a page of invoices in Go was how this went wrong: the list is capped,
// so a shop past the cap got a total that was quietly short, presented as if it
// were complete. An aggregate cannot be a partial sum.
//
// today must be the shop's local calendar date. due_on is stored as a bare
// YYYY-MM-DD string, so comparing it to a timestamp mixes a calendar date with
// an instant and makes an invoice "overdue" partway through the day it is
// actually due. Comparing two date strings is the whole fix.
func (s *Store) OutstandingPayables(ctx context.Context, today time.Time) (PayablesOwed, error) {
	var owed PayablesOwed
	date := today.Format("2006-01-02")
	err := s.db.QueryRowContext(ctx, `
		SELECT COALESCE(SUM(total_cents - paid_cents), 0),
		       COALESCE(SUM(CASE WHEN due_on < ? THEN total_cents - paid_cents ELSE 0 END), 0),
		       COUNT(*),
		       COALESCE(SUM(CASE WHEN due_on < ? THEN 1 ELSE 0 END), 0)
		FROM supplier_invoices
		WHERE status IN ('open', 'part_paid')`, date, date).
		Scan(&owed.Total, &owed.Overdue, &owed.Count, &owed.OverdueCount)
	if err != nil {
		return PayablesOwed{}, wrap("total outstanding payables", err)
	}
	return owed, nil
}
