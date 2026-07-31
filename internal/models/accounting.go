package models

import (
	"time"

	"github.com/channyeintun/pos/internal/money"
)

// Account types.
const (
	AccountAsset     = "asset"
	AccountLiability = "liability"
	AccountEquity    = "equity"
	AccountIncome    = "income"
	AccountExpense   = "expense"
)

// System account codes. The posting rules reference these by code so a shop
// can rename an account without breaking the books.
const (
	AcctCashDrawer     = "1000"
	AcctCashFloat      = "1005"
	AcctCardClearing   = "1010"
	AcctMobileClearing = "1020"
	AcctOtherTender    = "1090"
	AcctReceivable     = "1100"
	AcctInventory      = "1200"
	AcctPayable        = "2000"
	AcctGRNI           = "2050"
	AcctTaxPayable     = "2100"
	AcctVoucher        = "2200"
	AcctOwnerCapital   = "3000"
	AcctRetained       = "3900"
	AcctSalesRevenue   = "4000"
	AcctSalesDiscount  = "4100"
	AcctCOGS           = "5000"
	AcctWaste          = "5100"
	AcctStockAdjust    = "5200"
	AcctCashOverShort  = "7000"
)

// Journal source types, recording what caused a posting.
const (
	SourceSale            = "sale"
	SourceRefund          = "refund"
	SourceVoid            = "void"
	SourceGoodsReceipt    = "goods_receipt"
	SourceSupplierPayment = "supplier_payment"
	SourceExpense         = "expense"
	SourceWaste           = "waste"
	SourceStockAdjust     = "stock_adjust"
	SourceStockCount      = "stock_count"
	SourceCashMovement    = "cash_movement"
	SourceShiftClose      = "shift_close"
	SourceOpening         = "opening"
	SourceManual          = "manual"
)

// Account is one line of the chart of accounts.
type Account struct {
	ID          int64
	Code        string
	Name        string
	Type        string
	NormalSide  string
	Description string
	IsSystem    bool
	IsActive    bool
	SortOrder   int

	// Balance is derived from the journal lines, never stored on the row.
	Debits  money.Amount
	Credits money.Amount
}

// Balance returns the account balance on its normal side, so an asset with
// more debits than credits reads positive and so does a liability with more
// credits than debits.
func (a Account) Balance() money.Amount {
	if a.NormalSide == "credit" {
		return a.Credits - a.Debits
	}
	return a.Debits - a.Credits
}

// Signed returns debits minus credits, the raw ledger position. Assets and
// expenses are positive; liabilities, equity, and income are negative.
func (a Account) Signed() money.Amount { return a.Debits - a.Credits }

// TypeLabel renders the account type for display.
func (a Account) TypeLabel() string {
	switch a.Type {
	case AccountAsset:
		return "Asset"
	case AccountLiability:
		return "Liability"
	case AccountEquity:
		return "Equity"
	case AccountIncome:
		return "Income"
	case AccountExpense:
		return "Expense"
	}
	return a.Type
}

// IsContra reports whether the account runs against its type's usual side,
// such as sales discounts sitting inside income but increasing on debit.
func (a Account) IsContra() bool {
	switch a.Type {
	case AccountAsset, AccountExpense:
		return a.NormalSide == "credit"
	default:
		return a.NormalSide == "debit"
	}
}

// JournalEntry is one balanced transaction in the books.
type JournalEntry struct {
	ID         int64
	EntryNo    string
	OccurredAt time.Time // value time: when it economically happened
	CreatedAt  time.Time // booking time: when it was written down
	SourceType string
	SourceID   int64
	Memo       string
	ReversesID int64
	ReversedBy int64 // filled by the loader; the other half of the link
	UserID     int64
	UserName   string
	Lines      []JournalLine
}

// Total returns the entry's size, which is its debit total (equal to credits).
func (e JournalEntry) Total() money.Amount {
	var total money.Amount
	for _, l := range e.Lines {
		total += l.Debit
	}
	return total
}

// IsBalanced reports whether debits equal credits.
func (e JournalEntry) IsBalanced() bool {
	var debits, credits money.Amount
	for _, l := range e.Lines {
		debits += l.Debit
		credits += l.Credit
	}
	return debits == credits
}

// SourceLabel renders what caused the entry.
func (e JournalEntry) SourceLabel() string {
	switch e.SourceType {
	case SourceSale:
		return "Sale"
	case SourceRefund:
		return "Refund"
	case SourceVoid:
		return "Void"
	case SourceGoodsReceipt:
		return "Goods received"
	case SourceSupplierPayment:
		return "Supplier payment"
	case SourceExpense:
		return "Expense"
	case SourceWaste:
		return "Waste"
	case SourceStockAdjust:
		return "Stock adjustment"
	case SourceStockCount:
		return "Stock count"
	case SourceCashMovement:
		return "Drawer movement"
	case SourceShiftClose:
		return "Shift close"
	case SourceOpening:
		return "Opening balance"
	case SourceManual:
		return "Manual entry"
	}
	return e.SourceType
}

// JournalLine is one side of one movement.
type JournalLine struct {
	ID          int64
	EntryID     int64
	AccountID   int64
	AccountCode string
	AccountName string
	Debit       money.Amount
	Credit      money.Amount
	Memo        string
}

// LedgerRow is a general-ledger line with the running balance after it.
type LedgerRow struct {
	Entry   JournalEntry
	Line    JournalLine
	Balance money.Amount
}

// TrialBalance is every account with its debit and credit totals.
type TrialBalance struct {
	Accounts     []Account
	TotalDebits  money.Amount
	TotalCredits money.Amount
	From         time.Time
	To           time.Time
}

// IsBalanced reports whether the books balance, which they must.
func (t TrialBalance) IsBalanced() bool { return t.TotalDebits == t.TotalCredits }

// Difference returns the amount by which the books fail to balance.
func (t TrialBalance) Difference() money.Amount { return t.TotalDebits - t.TotalCredits }

// IncomeStatement is the profit and loss for a period.
type IncomeStatement struct {
	Revenue      []Account
	Expenses     []Account
	TotalRevenue money.Amount
	CostOfSales  money.Amount
	GrossProfit  money.Amount
	TotalExpense money.Amount
	NetProfit    money.Amount
	From         time.Time
	To           time.Time
}

// GrossMarginPct returns gross profit as a percentage of revenue.
func (i IncomeStatement) GrossMarginPct() float64 {
	if i.TotalRevenue == 0 {
		return 0
	}
	return float64(i.GrossProfit) / float64(i.TotalRevenue) * 100
}

// NetMarginPct returns net profit as a percentage of revenue.
func (i IncomeStatement) NetMarginPct() float64 {
	if i.TotalRevenue == 0 {
		return 0
	}
	return float64(i.NetProfit) / float64(i.TotalRevenue) * 100
}

// BalanceSheet is the position at a point in time.
type BalanceSheet struct {
	Assets           []Account
	Liabilities      []Account
	Equity           []Account
	TotalAssets      money.Amount
	TotalLiabilities money.Amount
	TotalEquity      money.Amount
	RetainedProfit   money.Amount // profit for all time, not yet moved to equity
	AsOf             time.Time
}

// IsBalanced reports whether assets equal liabilities plus equity.
func (b BalanceSheet) IsBalanced() bool {
	return b.TotalAssets == b.TotalLiabilities+b.TotalEquity+b.RetainedProfit
}

// Difference returns the gap in the accounting equation.
func (b BalanceSheet) Difference() money.Amount {
	return b.TotalAssets - (b.TotalLiabilities + b.TotalEquity + b.RetainedProfit)
}

// FiscalPeriod is a reporting window that can be closed against further posting.
type FiscalPeriod struct {
	ID       int64
	StartsOn time.Time
	EndsOn   time.Time
	Status   string
	ClosedAt *time.Time
	ClosedBy int64
	Notes    string
}

// IsClosed reports whether the period has been reported and locked.
func (p FiscalPeriod) IsClosed() bool { return p.Status == "closed" }

// SupplierInvoice is money the shop owes a supplier.
type SupplierInvoice struct {
	ID           int64
	InvoiceNo    string
	SupplierID   int64
	SupplierName string
	POID         int64
	PONo         string
	IssuedOn     time.Time
	DueOn        time.Time
	Total        money.Amount
	Paid         money.Amount
	Status       string
	Reference    string
	Notes        string
	CreatedAt    time.Time
}

// Outstanding returns what is still owed on the invoice.
func (i SupplierInvoice) Outstanding() money.Amount { return i.Total - i.Paid }

// DaysOverdue returns how far past its due date an unpaid invoice is.
func (i SupplierInvoice) DaysOverdue() int {
	if i.Status == "paid" || i.Status == "cancelled" {
		return 0
	}
	days := int(time.Since(i.DueOn).Hours() / 24)
	if days < 0 {
		return 0
	}
	return days
}

// AgeBucket groups the invoice for the payables aging report.
func (i SupplierInvoice) AgeBucket() string {
	switch d := i.DaysOverdue(); {
	case d == 0:
		return "current"
	case d <= 30:
		return "1-30"
	case d <= 60:
		return "31-60"
	case d <= 90:
		return "61-90"
	default:
		return "90+"
	}
}

// StatusLabel renders the invoice status for display.
func (i SupplierInvoice) StatusLabel() string {
	switch i.Status {
	case "open":
		return "Open"
	case "part_paid":
		return "Part paid"
	case "paid":
		return "Paid"
	case "cancelled":
		return "Cancelled"
	}
	return i.Status
}

// SupplierPayment is money paid against a supplier invoice.
type SupplierPayment struct {
	ID         int64
	InvoiceID  int64
	InvoiceNo  string
	SupplierID int64
	Amount     money.Amount
	PaidOn     time.Time
	Method     string
	Reference  string
	UserID     int64
	UserName   string
	CreatedAt  time.Time
}

// PayablesAging summarises what is owed, by how overdue it is.
type PayablesAging struct {
	Rows     []PayablesAgingRow
	Current  money.Amount
	Days30   money.Amount
	Days60   money.Amount
	Days90   money.Amount
	Days90UP money.Amount
	Total    money.Amount
}

// PayablesAgingRow is one supplier's outstanding balance, split by age.
type PayablesAgingRow struct {
	SupplierID   int64
	SupplierName string
	Current      money.Amount
	Days30       money.Amount
	Days60       money.Amount
	Days90       money.Amount
	Days90UP     money.Amount
	Total        money.Amount
}

// Expense is an operating cost booked against an expense account.
type Expense struct {
	ID           int64
	Reference    string
	AccountID    int64
	AccountCode  string
	AccountName  string
	SupplierID   int64
	SupplierName string
	SpentOn      time.Time
	Amount       money.Amount
	Tax          money.Amount
	Method       string
	Memo         string
	UserID       int64
	UserName     string
	CreatedAt    time.Time
}

// Net returns the expense excluding recoverable tax.
func (e Expense) Net() money.Amount { return e.Amount - e.Tax }
