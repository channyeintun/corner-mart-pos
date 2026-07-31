package store

import (
	"context"
	"fmt"
	"strconv"
	"time"

	"github.com/channyeintun/pos/internal/models"
	"github.com/channyeintun/pos/internal/money"
)

// isCostOfSales reports whether an expense account belongs above the gross
// profit line. The chart puts direct trading costs in the 5000s and overheads
// from 6000 up, which is the conventional layout.
func isCostOfSales(code string) bool {
	return len(code) > 0 && code[0] == '5'
}

// TrialBalanceFor lists every account with its debit and credit totals for a
// window, plus the totals that must agree if the books balance.
func (s *Store) TrialBalanceFor(ctx context.Context, from, to time.Time) (models.TrialBalance, error) {
	list, err := s.Accounts(ctx, &from, &to, true)
	if err != nil {
		return models.TrialBalance{}, err
	}
	tb := models.TrialBalance{From: from, To: to}
	for _, a := range list {
		if a.Debits == 0 && a.Credits == 0 {
			continue // an account with no activity adds nothing to the sheet
		}
		tb.Accounts = append(tb.Accounts, a)
		tb.TotalDebits += a.Debits
		tb.TotalCredits += a.Credits
	}
	return tb, nil
}

// IncomeStatementFor builds the profit and loss for a period.
func (s *Store) IncomeStatementFor(ctx context.Context, from, to time.Time) (models.IncomeStatement, error) {
	list, err := s.Accounts(ctx, &from, &to, true)
	if err != nil {
		return models.IncomeStatement{}, err
	}

	out := models.IncomeStatement{From: from, To: to}
	for _, a := range list {
		if a.Debits == 0 && a.Credits == 0 {
			continue
		}
		switch a.Type {
		case models.AccountIncome:
			// Credits less debits nets discounts out of revenue automatically.
			out.Revenue = append(out.Revenue, a)
			out.TotalRevenue += a.Credits - a.Debits
		case models.AccountExpense:
			out.Expenses = append(out.Expenses, a)
			spend := a.Debits - a.Credits
			if isCostOfSales(a.Code) {
				out.CostOfSales += spend
			} else {
				out.TotalExpense += spend
			}
		}
	}
	out.GrossProfit = out.TotalRevenue - out.CostOfSales
	out.NetProfit = out.GrossProfit - out.TotalExpense
	return out, nil
}

// BalanceSheet builds the position as at a moment.
//
// Profit that has not been journalled into equity is reported separately as
// retained profit, which is what makes the accounting equation hold without
// a year-end closing entry.
func (s *Store) BalanceSheet(ctx context.Context, asOf time.Time) (models.BalanceSheet, error) {
	end := asOf
	list, err := s.Accounts(ctx, nil, &end, true)
	if err != nil {
		return models.BalanceSheet{}, err
	}

	out := models.BalanceSheet{AsOf: asOf}
	var income, expense money.Amount
	for _, a := range list {
		if a.Debits == 0 && a.Credits == 0 {
			continue
		}
		switch a.Type {
		case models.AccountAsset:
			out.Assets = append(out.Assets, a)
			out.TotalAssets += a.Debits - a.Credits
		case models.AccountLiability:
			out.Liabilities = append(out.Liabilities, a)
			out.TotalLiabilities += a.Credits - a.Debits
		case models.AccountEquity:
			out.Equity = append(out.Equity, a)
			out.TotalEquity += a.Credits - a.Debits
		case models.AccountIncome:
			income += a.Credits - a.Debits
		case models.AccountExpense:
			expense += a.Debits - a.Credits
		}
	}
	out.RetainedProfit = income - expense
	return out, nil
}

// GeneralLedger returns every movement on one account with a running balance,
// opened by whatever the account carried before the window began.
func (s *Store) GeneralLedger(ctx context.Context, accountID int64, from, to time.Time, limit int) ([]models.LedgerRow, money.Amount, error) {
	if limit <= 0 {
		limit = 300
	}

	var opening int64
	err := s.db.QueryRowContext(ctx, `
		SELECT COALESCE(SUM(l.debit_cents - l.credit_cents), 0)
		FROM journal_lines l JOIN journal_entries e ON e.id = l.entry_id
		WHERE l.account_id = ? AND e.occurred_at < ?`,
		accountID, formatTime(from)).Scan(&opening)
	if err != nil {
		return nil, 0, wrap("ledger opening balance", err)
	}

	rows, err := s.db.QueryContext(ctx, `
		SELECT e.id, e.entry_no, e.occurred_at, e.source_type, COALESCE(e.source_id, 0), e.memo,
		       COALESCE(e.reverses_id, 0), COALESCE(u.name, 'System'),
		       l.id, l.debit_cents, l.credit_cents, l.memo
		FROM journal_lines l
		JOIN journal_entries e ON e.id = l.entry_id
		LEFT JOIN users u ON u.id = e.user_id
		WHERE l.account_id = ? AND e.occurred_at >= ? AND e.occurred_at < ?
		ORDER BY e.occurred_at, e.id, l.id
		LIMIT `+strconv.Itoa(limit),
		accountID, formatTime(from), formatTime(to))
	if err != nil {
		return nil, 0, wrap("general ledger", err)
	}
	defer rows.Close()

	balance := money.Amount(opening)
	var out []models.LedgerRow
	for rows.Next() {
		var (
			r             models.LedgerRow
			occurredAt    string
			debit, credit int64
		)
		err := rows.Scan(&r.Entry.ID, &r.Entry.EntryNo, &occurredAt, &r.Entry.SourceType,
			&r.Entry.SourceID, &r.Entry.Memo, &r.Entry.ReversesID, &r.Entry.UserName,
			&r.Line.ID, &debit, &credit, &r.Line.Memo)
		if err != nil {
			return nil, 0, wrap("scan ledger row", err)
		}
		r.Entry.OccurredAt = parseTime(occurredAt)
		r.Line.Debit = money.Amount(debit)
		r.Line.Credit = money.Amount(credit)
		balance += r.Line.Debit - r.Line.Credit
		r.Balance = balance
		out = append(out, r)
	}
	return out, money.Amount(opening), wrap("iterate ledger rows", rows.Err())
}

// --- accounts payable -------------------------------------------------------

// SupplierInvoices lists what the shop owes, optionally filtered by status.
func (s *Store) SupplierInvoices(ctx context.Context, status string, supplierID int64, limit int) ([]models.SupplierInvoice, error) {
	var (
		clauses []string
		args    []any
	)
	switch status {
	case "", "all":
	case "outstanding":
		clauses = append(clauses, "i.status IN ('open', 'part_paid')")
	default:
		clauses = append(clauses, "i.status = ?")
		args = append(args, status)
	}
	if supplierID > 0 {
		clauses = append(clauses, "i.supplier_id = ?")
		args = append(args, supplierID)
	}
	where := ""
	for i, c := range clauses {
		if i == 0 {
			where = " WHERE " + c
		} else {
			where += " AND " + c
		}
	}
	if limit <= 0 {
		limit = 200
	}

	rows, err := s.db.QueryContext(ctx, `
		SELECT i.id, i.invoice_no, i.supplier_id, s.name, COALESCE(i.po_id, 0), COALESCE(po.po_no, ''),
		       i.issued_on, i.due_on, i.total_cents, i.paid_cents, i.status, i.reference, i.notes, i.created_at
		FROM supplier_invoices i
		JOIN suppliers s ON s.id = i.supplier_id
		LEFT JOIN purchase_orders po ON po.id = i.po_id`+where+`
		ORDER BY i.due_on, i.id DESC LIMIT `+strconv.Itoa(limit), args...)
	if err != nil {
		return nil, wrap("list supplier invoices", err)
	}
	defer rows.Close()

	var out []models.SupplierInvoice
	for rows.Next() {
		var (
			inv                    models.SupplierInvoice
			issued, due, createdAt string
			total, paid            int64
		)
		if err := rows.Scan(&inv.ID, &inv.InvoiceNo, &inv.SupplierID, &inv.SupplierName, &inv.POID, &inv.PONo,
			&issued, &due, &total, &paid, &inv.Status, &inv.Reference, &inv.Notes, &createdAt); err != nil {
			return nil, wrap("scan supplier invoice", err)
		}
		inv.IssuedOn = parseTime(issued)
		inv.DueOn = parseTime(due)
		inv.CreatedAt = parseTime(createdAt)
		inv.Total = money.Amount(total)
		inv.Paid = money.Amount(paid)
		out = append(out, inv)
	}
	return out, wrap("iterate supplier invoices", rows.Err())
}

// SupplierInvoice loads one invoice.
func (s *Store) SupplierInvoice(ctx context.Context, id int64) (models.SupplierInvoice, error) {
	list, err := s.SupplierInvoices(ctx, "all", 0, 0)
	if err != nil {
		return models.SupplierInvoice{}, err
	}
	for _, inv := range list {
		if inv.ID == id {
			return inv, nil
		}
	}
	return models.SupplierInvoice{}, fmt.Errorf("load supplier invoice: %w", ErrNotFound)
}

// PayablesAgingReport groups outstanding supplier balances by how overdue
// they are, which is the report that tells a shop owner what to pay next.
func (s *Store) PayablesAgingReport(ctx context.Context) (models.PayablesAging, error) {
	invoices, err := s.SupplierInvoices(ctx, "outstanding", 0, 0)
	if err != nil {
		return models.PayablesAging{}, err
	}

	bySupplier := map[int64]*models.PayablesAgingRow{}
	var report models.PayablesAging

	for _, inv := range invoices {
		row, ok := bySupplier[inv.SupplierID]
		if !ok {
			row = &models.PayablesAgingRow{SupplierID: inv.SupplierID, SupplierName: inv.SupplierName}
			bySupplier[inv.SupplierID] = row
		}
		amount := inv.Outstanding()
		switch inv.AgeBucket() {
		case "current":
			row.Current += amount
			report.Current += amount
		case "1-30":
			row.Days30 += amount
			report.Days30 += amount
		case "31-60":
			row.Days60 += amount
			report.Days60 += amount
		case "61-90":
			row.Days90 += amount
			report.Days90 += amount
		default:
			row.Days90UP += amount
			report.Days90UP += amount
		}
		row.Total += amount
		report.Total += amount
	}

	for _, row := range bySupplier {
		report.Rows = append(report.Rows, *row)
	}
	sortAgingRows(report.Rows)
	return report, nil
}

func sortAgingRows(rows []models.PayablesAgingRow) {
	// Biggest debt first: that is the order a shop owner reads it in.
	for i := 1; i < len(rows); i++ {
		for j := i; j > 0 && rows[j].Total > rows[j-1].Total; j-- {
			rows[j], rows[j-1] = rows[j-1], rows[j]
		}
	}
}
