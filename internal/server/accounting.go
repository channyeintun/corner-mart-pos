package server

import (
	"encoding/csv"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/channyeintun/pos/internal/models"
	"github.com/channyeintun/pos/internal/money"
	"github.com/channyeintun/pos/internal/store"
)

// accountingData assembles whichever accounting view the query string asks for.
func (s *Server) accountingData(r *http.Request) (map[string]any, error) {
	from, to, label, period := dateRange(r, s.tr(r))
	view := queryString(r, "view")
	if view == "" {
		view = "summary"
	}

	data := map[string]any{
		"View":       view,
		"RangeLabel": label,
		"Period":     period,
		"From":       from,
		"To":         to.AddDate(0, 0, -1),
	}

	switch view {
	case "summary":
		income, err := s.store.IncomeStatementFor(r.Context(), from, to)
		if err != nil {
			return nil, err
		}
		sheet, err := s.store.BalanceSheet(r.Context(), to)
		if err != nil {
			return nil, err
		}
		health, err := s.store.CheckLedger(r.Context())
		if err != nil {
			return nil, err
		}
		payables, err := s.store.PayablesAgingReport(r.Context())
		if err != nil {
			return nil, err
		}
		data["Income"] = income
		data["Sheet"] = sheet
		data["Health"] = health
		data["Payables"] = payables

	case "pl":
		income, err := s.store.IncomeStatementFor(r.Context(), from, to)
		if err != nil {
			return nil, err
		}
		data["Income"] = income

	case "balance":
		sheet, err := s.store.BalanceSheet(r.Context(), to)
		if err != nil {
			return nil, err
		}
		data["Sheet"] = sheet

	case "trial":
		tb, err := s.store.TrialBalanceFor(r.Context(), from, to)
		if err != nil {
			return nil, err
		}
		data["Trial"] = tb

	case "journal":
		filter := store.JournalFilter{
			From:       &from,
			To:         &to,
			SourceType: queryString(r, "source"),
			AccountID:  queryInt(r, "account"),
			Search:     queryString(r, "q"),
			Limit:      100,
		}
		entries, err := s.store.Journal(r.Context(), filter)
		if err != nil {
			return nil, err
		}
		accountList, err := s.store.Accounts(r.Context(), nil, nil, true)
		if err != nil {
			return nil, err
		}
		data["Entries"] = entries
		data["AllAccounts"] = accountList
		data["Source"] = filter.SourceType
		data["AccountID"] = filter.AccountID
		data["Search"] = filter.Search

	case "ledger":
		accountList, err := s.store.Accounts(r.Context(), &from, &to, true)
		if err != nil {
			return nil, err
		}
		accountID := queryInt(r, "account")
		if accountID == 0 && len(accountList) > 0 {
			accountID = accountList[0].ID
		}
		rows, opening, err := s.store.GeneralLedger(r.Context(), accountID, from, to, 300)
		if err != nil {
			return nil, err
		}
		account, err := s.store.Account(r.Context(), accountID)
		if err != nil {
			return nil, err
		}
		data["AllAccounts"] = accountList
		data["Account"] = account
		data["AccountID"] = accountID
		data["Rows"] = rows
		data["Opening"] = opening

	case "accounts":
		accountList, err := s.store.Accounts(r.Context(), nil, nil, true)
		if err != nil {
			return nil, err
		}
		data["AllAccounts"] = accountList

	case "periods":
		periods, err := s.store.FiscalPeriods(r.Context(), 24)
		if err != nil {
			return nil, err
		}
		data["Periods"] = periods

	default:
		return nil, fmt.Errorf("accounting: %w: unknown view %q", store.ErrNotFound, view)
	}
	return data, nil
}

func (s *Server) getAccounting(w http.ResponseWriter, r *http.Request) {
	data, err := s.accountingData(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	data["Title"] = s.tr(r).T("common.accounting")
	data["Nav"] = "accounting"
	s.renderPage(w, r, "accounting", data)
}

// getAccountingBody swaps the report body when the view or period changes.
func (s *Server) getAccountingBody(w http.ResponseWriter, r *http.Request) {
	data, err := s.accountingData(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.renderFragment(w, r, "accounting", "accounting_body", data)
}

func (s *Server) postAccount(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		s.fail(w, r, err)
		return
	}
	_, err := s.store.SaveAccount(r.Context(), models.Account{
		ID:          pathID(r, "id"),
		Code:        formString(r, "code"),
		Name:        formString(r, "name"),
		Type:        formString(r, "type"),
		NormalSide:  formString(r, "normal_side"),
		Description: formString(r, "description"),
		SortOrder:   int(formInt(r, "sort_order")),
		IsActive:    formBool(r, "is_active"),
	})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.store.Audit(r.Context(), currentUser(r).ID, "account saved", "account", pathID(r, "id"), formString(r, "code"))
	s.toast(w, "success", s.tr(r).T("toast.account_saved"))
	s.closeModal(w)
	s.renderAccountingBody(w, r)
}

func (s *Server) postDeleteAccount(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		s.fail(w, r, err)
		return
	}
	if err := s.store.DeleteAccount(r.Context(), pathID(r, "id")); err != nil {
		s.fail(w, r, err)
		return
	}
	s.toast(w, "info", s.tr(r).T("toast.account_removed"))
	s.renderAccountingBody(w, r)
}

func (s *Server) postClosePeriod(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		s.fail(w, r, err)
		return
	}
	month, err := time.ParseInLocation("2006-01", formString(r, "month"), time.Local)
	if err != nil {
		s.fail(w, r, fmt.Errorf("close period: %w: pick a month", store.ErrConflict))
		return
	}
	if err := s.store.ClosePeriod(r.Context(), month, currentUser(r).ID, formString(r, "notes")); err != nil {
		s.fail(w, r, err)
		return
	}
	s.store.Audit(r.Context(), currentUser(r).ID, "period closed", "fiscal_period", 0, month.Format("January 2006"))
	s.toast(w, "success", s.tr(r).T("toast.period_closed", month.Format("January 2006")))
	s.renderAccountingBody(w, r)
}

func (s *Server) postReopenPeriod(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		s.fail(w, r, err)
		return
	}
	id := pathID(r, "id")
	if err := s.store.ReopenPeriod(r.Context(), id); err != nil {
		s.fail(w, r, err)
		return
	}
	s.store.Audit(r.Context(), currentUser(r).ID, "period reopened", "fiscal_period", id,
		"reopened by "+currentUser(r).Name)
	s.toast(w, "info", s.tr(r).T("toast.period_reopened"))
	s.renderAccountingBody(w, r)
}

func (s *Server) renderAccountingBody(w http.ResponseWriter, r *http.Request) {
	data, err := s.accountingData(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.renderFragment(w, r, "accounting", "accounting_body", data)
}

// getAccountingExport streams the current accounting view as CSV.
func (s *Server) getAccountingExport(w http.ResponseWriter, r *http.Request) {
	from, to, label, _ := dateRange(r, s.tr(r))
	view := queryString(r, "view")
	if view == "" {
		view = "trial"
	}

	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition",
		fmt.Sprintf(`attachment; filename="%s-%s.csv"`, view, from.Format("2006-01-02")))

	cw := csv.NewWriter(w)
	defer cw.Flush()
	cw.Write([]string{"Report", view, "Period", label})
	cw.Write(nil)

	switch view {
	case "pl":
		income, err := s.store.IncomeStatementFor(r.Context(), from, to)
		if err != nil {
			s.log.Error("export profit and loss", "error", err)
			return
		}
		cw.Write([]string{"Section", "Code", "Account", "Amount"})
		for _, a := range income.Revenue {
			cw.Write([]string{"Revenue", a.Code, a.Name, (a.Credits - a.Debits).String()})
		}
		for _, a := range income.Expenses {
			cw.Write([]string{"Expense", a.Code, a.Name, (a.Debits - a.Credits).String()})
		}
		cw.Write(nil)
		cw.Write([]string{"", "", "Revenue", income.TotalRevenue.String()})
		cw.Write([]string{"", "", "Cost of sales", income.CostOfSales.String()})
		cw.Write([]string{"", "", "Gross profit", income.GrossProfit.String()})
		cw.Write([]string{"", "", "Operating costs", income.TotalExpense.String()})
		cw.Write([]string{"", "", "Net profit", income.NetProfit.String()})

	case "balance":
		sheet, err := s.store.BalanceSheet(r.Context(), to)
		if err != nil {
			s.log.Error("export balance sheet", "error", err)
			return
		}
		cw.Write([]string{"Section", "Code", "Account", "Amount"})
		for _, a := range sheet.Assets {
			cw.Write([]string{"Asset", a.Code, a.Name, a.Signed().String()})
		}
		for _, a := range sheet.Liabilities {
			cw.Write([]string{"Liability", a.Code, a.Name, (a.Credits - a.Debits).String()})
		}
		for _, a := range sheet.Equity {
			cw.Write([]string{"Equity", a.Code, a.Name, (a.Credits - a.Debits).String()})
		}
		cw.Write(nil)
		cw.Write([]string{"", "", "Total assets", sheet.TotalAssets.String()})
		cw.Write([]string{"", "", "Total liabilities", sheet.TotalLiabilities.String()})
		cw.Write([]string{"", "", "Total equity", sheet.TotalEquity.String()})
		cw.Write([]string{"", "", "Retained profit", sheet.RetainedProfit.String()})

	case "journal":
		entries, err := s.store.Journal(r.Context(), store.JournalFilter{From: &from, To: &to, Limit: 5000})
		if err != nil {
			s.log.Error("export journal", "error", err)
			return
		}
		cw.Write([]string{"Entry", "Value date", "Booked", "Source", "Memo", "Code", "Account", "Debit", "Credit"})
		for _, e := range entries {
			for _, l := range e.Lines {
				cw.Write([]string{
					e.EntryNo, e.OccurredAt.Local().Format(time.RFC3339),
					e.CreatedAt.Local().Format(time.RFC3339), e.SourceLabel(), e.Memo,
					l.AccountCode, l.AccountName, l.Debit.String(), l.Credit.String(),
				})
			}
		}

	default:
		tb, err := s.store.TrialBalanceFor(r.Context(), from, to)
		if err != nil {
			s.log.Error("export trial balance", "error", err)
			return
		}
		cw.Write([]string{"Code", "Account", "Type", "Debits", "Credits", "Balance"})
		for _, a := range tb.Accounts {
			cw.Write([]string{a.Code, a.Name, a.TypeLabel(), a.Debits.String(), a.Credits.String(), a.Balance().String()})
		}
		cw.Write(nil)
		cw.Write([]string{"", "Totals", "", tb.TotalDebits.String(), tb.TotalCredits.String(), tb.Difference().String()})
	}
}

// --- expenses ---------------------------------------------------------------

func (s *Server) expensesData(r *http.Request) (map[string]any, error) {
	from, to, label, period := dateRange(r, s.tr(r))
	end := to.AddDate(0, 0, -1)

	list, err := s.store.Expenses(r.Context(), from, end, queryInt(r, "account"), 200)
	if err != nil {
		return nil, err
	}
	accountList, err := s.store.ExpenseAccounts(r.Context())
	if err != nil {
		return nil, err
	}
	suppliers, err := s.store.Suppliers(r.Context(), false)
	if err != nil {
		return nil, err
	}
	methods, err := s.store.PaymentMethods(r.Context(), false)
	if err != nil {
		return nil, err
	}
	total, err := s.store.ExpenseTotal(r.Context(), from, end)
	if err != nil {
		return nil, err
	}

	byAccount := map[string]money.Amount{}
	for _, e := range list {
		byAccount[e.AccountName] += e.Amount
	}

	return map[string]any{
		"Expenses":        list,
		"ExpenseAccounts": accountList,
		"Suppliers":       suppliers,
		"Methods":         methods,
		"Total":           total,
		"ByAccount":       byAccount,
		"RangeLabel":      label,
		"Period":          period,
		"Today":           time.Now().Format("2006-01-02"),
	}, nil
}

func (s *Server) getExpenses(w http.ResponseWriter, r *http.Request) {
	data, err := s.expensesData(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	data["Title"] = s.tr(r).T("common.expenses")
	data["Nav"] = "accounting"
	s.renderPage(w, r, "expenses", data)
}

func (s *Server) postExpense(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		s.fail(w, r, err)
		return
	}
	spentOn := time.Now()
	if raw := formString(r, "spent_on"); raw != "" {
		if t, err := time.ParseInLocation("2006-01-02", raw, time.Local); err == nil {
			spentOn = t
		}
	}

	_, err := s.store.RecordExpense(r.Context(), models.Expense{
		Reference:  formString(r, "reference"),
		AccountID:  formInt(r, "account_id"),
		SupplierID: formInt(r, "supplier_id"),
		SpentOn:    spentOn,
		Amount:     formMoney(r, "amount"),
		Tax:        formMoney(r, "tax"),
		Method:     formString(r, "method"),
		Memo:       formString(r, "memo"),
		UserID:     currentUser(r).ID,
	})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.store.Audit(r.Context(), currentUser(r).ID, "expense recorded", "expense", 0, formString(r, "memo"))
	s.toast(w, "success", s.tr(r).T("toast.expense_recorded"))

	data, err := s.expensesData(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.renderFragment(w, r, "expenses", "expense_list", data)
}

// --- payables ---------------------------------------------------------------

func (s *Server) payablesData(r *http.Request) (map[string]any, error) {
	status := queryString(r, "status")
	if status == "" {
		status = "outstanding"
	}
	invoices, err := s.store.SupplierInvoices(r.Context(), status, queryInt(r, "supplier"), 200)
	if err != nil {
		return nil, err
	}
	aging, err := s.store.PayablesAgingReport(r.Context())
	if err != nil {
		return nil, err
	}
	suppliers, err := s.store.Suppliers(r.Context(), false)
	if err != nil {
		return nil, err
	}
	methods, err := s.store.PaymentMethods(r.Context(), false)
	if err != nil {
		return nil, err
	}
	payments, err := s.store.SupplierPayments(r.Context(), 0, 25)
	if err != nil {
		return nil, err
	}

	return map[string]any{
		"Invoices":  invoices,
		"Aging":     aging,
		"Suppliers": suppliers,
		"Methods":   methods,
		"Payments":  payments,
		"Status":    status,
		"Today":     time.Now().Format("2006-01-02"),
		"DueSoon":   time.Now().AddDate(0, 0, 30).Format("2006-01-02"),
	}, nil
}

func (s *Server) getPayables(w http.ResponseWriter, r *http.Request) {
	data, err := s.payablesData(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	data["Title"] = s.tr(r).T("common.payables")
	data["Nav"] = "accounting"
	s.renderPage(w, r, "payables", data)
}

func (s *Server) getPayInvoiceForm(w http.ResponseWriter, r *http.Request) {
	invoice, err := s.store.SupplierInvoice(r.Context(), pathID(r, "id"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	methods, err := s.store.PaymentMethods(r.Context(), false)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	payments, err := s.store.SupplierPayments(r.Context(), invoice.ID, 20)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.renderFragment(w, r, "payables", "pay_modal", map[string]any{
		"Invoice":  invoice,
		"Methods":  methods,
		"Payments": payments,
		"Today":    time.Now().Format("2006-01-02"),
	})
}

func (s *Server) postPayInvoice(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		s.fail(w, r, err)
		return
	}
	paidOn := time.Now()
	if raw := formString(r, "paid_on"); raw != "" {
		if t, err := time.ParseInLocation("2006-01-02", raw, time.Local); err == nil {
			paidOn = t
		}
	}
	amount := formMoney(r, "amount")

	err := s.store.PaySupplierInvoice(r.Context(), pathID(r, "id"), amount,
		formString(r, "method"), formString(r, "reference"), paidOn, currentUser(r).ID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.store.Audit(r.Context(), currentUser(r).ID, "supplier paid", "supplier_invoice", pathID(r, "id"),
		amount.String())
	s.toast(w, "success", s.tr(r).T("toast.paid", amount.String()))
	s.closeModal(w)
	s.renderPayables(w, r)
}

func (s *Server) postSupplierInvoice(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		s.fail(w, r, err)
		return
	}
	issued := time.Now()
	if raw := formString(r, "issued_on"); raw != "" {
		if t, err := time.ParseInLocation("2006-01-02", raw, time.Local); err == nil {
			issued = t
		}
	}
	due := issued.AddDate(0, 0, 30)
	if raw := formString(r, "due_on"); raw != "" {
		if t, err := time.ParseInLocation("2006-01-02", raw, time.Local); err == nil {
			due = t
		}
	}

	invoice, err := s.store.CreateSupplierInvoice(r.Context(), formInt(r, "supplier_id"),
		formMoney(r, "total"), issued, due, formString(r, "reference"), formString(r, "notes"),
		currentUser(r).ID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.store.Audit(r.Context(), currentUser(r).ID, "supplier invoice raised", "supplier_invoice",
		invoice.ID, invoice.InvoiceNo)
	s.toast(w, "success", s.tr(r).T("toast.invoice_raised", invoice.InvoiceNo))
	s.renderPayables(w, r)
}

func (s *Server) postCancelInvoice(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		s.fail(w, r, err)
		return
	}
	err := s.store.CancelSupplierInvoice(r.Context(), pathID(r, "id"), currentUser(r).ID,
		formString(r, "reason"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.toast(w, "info", s.tr(r).T("toast.invoice_cancelled"))
	s.renderPayables(w, r)
}

func (s *Server) renderPayables(w http.ResponseWriter, r *http.Request) {
	data, err := s.payablesData(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.renderFragment(w, r, "payables", "payables_body", data)
}

// bucketLabel renders an aging bucket for the payables report.
func bucketLabel(bucket string) string {
	switch bucket {
	case "current":
		return "Not yet due"
	case "1-30":
		return "1–30 days"
	case "31-60":
		return "31–60 days"
	case "61-90":
		return "61–90 days"
	}
	return "Over 90 days"
}

var _ = strconv.Itoa
