package store

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/channyeintun/pos/internal/models"
	"github.com/channyeintun/pos/internal/money"
)

// balances sums the ledger position of one account by code.
func balanceOf(t *testing.T, s *Store, ctx context.Context, code string) money.Amount {
	t.Helper()
	list, err := s.Accounts(ctx, nil, nil, true)
	if err != nil {
		t.Fatalf("accounts: %v", err)
	}
	for _, a := range list {
		if a.Code == code {
			return a.Signed()
		}
	}
	t.Fatalf("no account with code %s", code)
	return 0
}

// assertBooksBalance is the invariant that must hold after anything at all.
func assertBooksBalance(t *testing.T, s *Store, ctx context.Context) {
	t.Helper()
	health, err := s.CheckLedger(ctx)
	if err != nil {
		t.Fatalf("check ledger: %v", err)
	}
	if health.TotalDebits != health.TotalCredits {
		t.Errorf("debits %s do not equal credits %s", health.TotalDebits, health.TotalCredits)
	}
	if len(health.UnbalancedIDs) != 0 {
		t.Errorf("unbalanced entries: %v", health.UnbalancedIDs)
	}
	if health.EquationGap != 0 {
		t.Errorf("the accounting equation is out by %s", health.EquationGap)
	}
	if !health.OK() {
		t.Errorf("ledger health failed: %+v", health)
	}
}

func TestPostRefusesAnUnbalancedEntry(t *testing.T) {
	s, ctx := newTestStore(t)

	_, err := s.PostStandalone(ctx, JournalDraft{
		SourceType: models.SourceManual,
		Memo:       "wrong",
		Lines: []Posting{
			Dr(models.AcctCashDrawer, 1000, ""),
			Cr(models.AcctSalesRevenue, 900, ""),
		},
	})
	if !errors.Is(err, ErrConflict) {
		t.Fatalf("an unbalanced entry should be refused, got %v", err)
	}

	// One-sided entries are refused too: money must come from somewhere.
	_, err = s.PostStandalone(ctx, JournalDraft{
		SourceType: models.SourceManual,
		Lines:      []Posting{Dr(models.AcctCashDrawer, 1000, "")},
	})
	if !errors.Is(err, ErrConflict) {
		t.Fatalf("a one-sided entry should be refused, got %v", err)
	}

	// A posting cannot carry both sides, nor a negative amount.
	_, err = s.PostStandalone(ctx, JournalDraft{
		SourceType: models.SourceManual,
		Lines: []Posting{
			{AccountCode: models.AcctCashDrawer, Debit: 100, Credit: 100},
			Cr(models.AcctSalesRevenue, 100, ""),
		},
	})
	if !errors.Is(err, ErrConflict) {
		t.Fatalf("a two-sided posting should be refused, got %v", err)
	}
	_, err = s.PostStandalone(ctx, JournalDraft{
		SourceType: models.SourceManual,
		Lines: []Posting{
			Dr(models.AcctCashDrawer, -100, ""),
			Cr(models.AcctSalesRevenue, -100, ""),
		},
	})
	if !errors.Is(err, ErrConflict) {
		t.Fatalf("a negative posting should be refused, got %v", err)
	}

	// An unknown account is refused rather than silently invented.
	_, err = s.PostStandalone(ctx, JournalDraft{
		SourceType: models.SourceManual,
		Lines: []Posting{
			Dr("9999", 100, ""),
			Cr(models.AcctSalesRevenue, 100, ""),
		},
	})
	if !errors.Is(err, ErrConflict) {
		t.Fatalf("an unknown account should be refused, got %v", err)
	}
}

func TestPostedEntriesCannotBeChanged(t *testing.T) {
	s, ctx := newTestStore(t)

	id, err := s.PostStandalone(ctx, JournalDraft{
		SourceType: models.SourceManual,
		Memo:       "opening float",
		Lines: []Posting{
			Dr(models.AcctCashDrawer, 10000, ""),
			Cr(models.AcctOwnerCapital, 10000, ""),
		},
	})
	if err != nil {
		t.Fatalf("post: %v", err)
	}

	// Immutability is enforced by the database, not only by the application,
	// so going around the application changes nothing.
	if _, err := s.db.ExecContext(ctx,
		`UPDATE journal_entries SET memo = 'tampered' WHERE id = ?`, id); err == nil {
		t.Error("updating a posted entry should have been refused")
	}
	if _, err := s.db.ExecContext(ctx, `DELETE FROM journal_entries WHERE id = ?`, id); err == nil {
		t.Error("deleting a posted entry should have been refused")
	}
	if _, err := s.db.ExecContext(ctx,
		`UPDATE journal_lines SET debit_cents = 1 WHERE entry_id = ?`, id); err == nil {
		t.Error("updating a posted line should have been refused")
	}
	if _, err := s.db.ExecContext(ctx, `DELETE FROM journal_lines WHERE entry_id = ?`, id); err == nil {
		t.Error("deleting a posted line should have been refused")
	}
}

func TestReversalLeavesTheOriginalAndNetsToZero(t *testing.T) {
	s, ctx := newTestStore(t)

	id, err := s.PostStandalone(ctx, JournalDraft{
		SourceType: models.SourceManual,
		Memo:       "a mistake",
		Lines: []Posting{
			Dr(models.AcctCashDrawer, 2500, ""),
			Cr(models.AcctSalesRevenue, 2500, ""),
		},
	})
	if err != nil {
		t.Fatalf("post: %v", err)
	}

	if err := s.ReverseEntry(ctx, id, "fixing it", 0); err != nil {
		t.Fatalf("reverse: %v", err)
	}

	// The original is still there — a correction adds, it never erases.
	entries, err := s.Journal(ctx, JournalFilter{Limit: 10})
	if err != nil {
		t.Fatalf("journal: %v", err)
	}
	if len(entries) != 2 {
		t.Fatalf("expected the original and its reversal, got %d entries", len(entries))
	}

	var linked bool
	for _, e := range entries {
		if e.ReversesID == id {
			linked = true
		}
	}
	if !linked {
		t.Error("the reversal is not linked back to what it reverses")
	}

	// Economically the pair nets to nothing.
	if got := balanceOf(t, s, ctx, models.AcctCashDrawer); got != 0 {
		t.Errorf("cash after reversal = %s, want 0", got)
	}
	assertBooksBalance(t, s, ctx)
}

func TestAClosedPeriodRefusesPosting(t *testing.T) {
	s, ctx := newTestStore(t)

	// Month arithmetic from "today" is unsafe on a 31st, so anchor on the 1st.
	now := time.Now()
	lastMonth := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.Local).AddDate(0, -1, 0)
	if err := s.ClosePeriod(ctx, lastMonth, 0, "reported"); err != nil {
		t.Fatalf("close period: %v", err)
	}

	_, err := s.PostStandalone(ctx, JournalDraft{
		OccurredAt: time.Date(lastMonth.Year(), lastMonth.Month(), 15, 12, 0, 0, 0, time.Local),
		SourceType: models.SourceManual,
		Lines: []Posting{
			Dr(models.AcctCashDrawer, 100, ""),
			Cr(models.AcctSalesRevenue, 100, ""),
		},
	})
	if !errors.Is(err, ErrConflict) {
		t.Fatalf("backdating into a closed period should be refused, got %v", err)
	}

	// The current period still accepts the correction.
	if _, err := s.PostStandalone(ctx, JournalDraft{
		OccurredAt: time.Now(),
		SourceType: models.SourceManual,
		Lines: []Posting{
			Dr(models.AcctCashDrawer, 100, ""),
			Cr(models.AcctSalesRevenue, 100, ""),
		},
	}); err != nil {
		t.Fatalf("posting into the open period: %v", err)
	}

	// A month that has not finished cannot be closed.
	if err := s.ClosePeriod(ctx, time.Now(), 0, ""); !errors.Is(err, ErrConflict) {
		t.Errorf("closing the current month should be refused, got %v", err)
	}
}

func TestSalePostsTheWholeTransaction(t *testing.T) {
	s, ctx := newTestStore(t)
	user := testUser(t, s, ctx)
	p := testProduct(t, s, ctx, "item", 1000, 400, 1000, 10)

	cart, _ := s.CurrentCart(ctx, user.ID)
	if err := s.AddToCart(ctx, cart.ID, p.ID, 1, nil); err != nil {
		t.Fatalf("add: %v", err)
	}
	// 10.00 plus 10% tax = 11.00, paid with 20.00 cash.
	result, err := s.Checkout(ctx, cart.ID, user.ID, 0, []Tender{{Method: "cash", Amount: 2000}})
	if err != nil {
		t.Fatalf("checkout: %v", err)
	}

	// Only the net cash stayed in the drawer.
	if got := balanceOf(t, s, ctx, models.AcctCashDrawer); got != 1100 {
		t.Errorf("cash = %s, want 11.00 (the 20.00 tender less 9.00 change)", got)
	}
	if got := balanceOf(t, s, ctx, models.AcctSalesRevenue); got != -1000 {
		t.Errorf("revenue = %s, want a 10.00 credit", got)
	}
	if got := balanceOf(t, s, ctx, models.AcctTaxPayable); got != -100 {
		t.Errorf("tax payable = %s, want a 1.00 credit", got)
	}
	if got := balanceOf(t, s, ctx, models.AcctCOGS); got != 400 {
		t.Errorf("cost of sales = %s, want 4.00", got)
	}
	// Inventory: 40.00 of opening stock in, 4.00 of it sold.
	if got := balanceOf(t, s, ctx, models.AcctInventory); got != 3600 {
		t.Errorf("inventory = %s, want 36.00", got)
	}
	assertBooksBalance(t, s, ctx)

	// Voiding reverses the posting rather than deleting it.
	if err := s.VoidSale(ctx, result.Sale.ID, user.ID, "rang up twice"); err != nil {
		t.Fatalf("void: %v", err)
	}
	if got := balanceOf(t, s, ctx, models.AcctCashDrawer); got != 0 {
		t.Errorf("cash after void = %s, want 0", got)
	}
	if got := balanceOf(t, s, ctx, models.AcctInventory); got != 4000 {
		t.Errorf("inventory after void = %s, want the full 40.00 back", got)
	}
	assertBooksBalance(t, s, ctx)
}

func TestSaleWithADiscountKeepsItVisible(t *testing.T) {
	s, ctx := newTestStore(t)
	user := testUser(t, s, ctx)
	p := testProduct(t, s, ctx, "item", 1000, 400, 0, 10)

	cart, _ := s.CurrentCart(ctx, user.ID)
	s.AddToCart(ctx, cart.ID, p.ID, 1, nil)
	if err := s.SetCartDiscount(ctx, cart.ID, 200); err != nil {
		t.Fatalf("discount: %v", err)
	}
	if _, err := s.Checkout(ctx, cart.ID, user.ID, 0, []Tender{{Method: "cash", Amount: 800}}); err != nil {
		t.Fatalf("checkout: %v", err)
	}

	// Revenue is booked at the full price and the discount shown against it,
	// so the shop can see what it gave away rather than only what it took.
	if got := balanceOf(t, s, ctx, models.AcctSalesRevenue); got != -1000 {
		t.Errorf("revenue = %s, want a 10.00 credit at full price", got)
	}
	if got := balanceOf(t, s, ctx, models.AcctSalesDiscount); got != 200 {
		t.Errorf("discounts = %s, want 2.00", got)
	}
	if got := balanceOf(t, s, ctx, models.AcctCashDrawer); got != 800 {
		t.Errorf("cash = %s, want 8.00", got)
	}
	assertBooksBalance(t, s, ctx)
}

func TestSplitTenderPostsToEachAccount(t *testing.T) {
	s, ctx := newTestStore(t)
	user := testUser(t, s, ctx)
	p := testProduct(t, s, ctx, "item", 5000, 2000, 0, 10)

	cart, _ := s.CurrentCart(ctx, user.ID)
	s.AddToCart(ctx, cart.ID, p.ID, 1, nil)
	_, err := s.Checkout(ctx, cart.ID, user.ID, 0, []Tender{
		{Method: "card", Amount: 3000},
		{Method: "cash", Amount: 2500},
	})
	if err != nil {
		t.Fatalf("checkout: %v", err)
	}

	if got := balanceOf(t, s, ctx, models.AcctCardClearing); got != 3000 {
		t.Errorf("card clearing = %s, want 30.00", got)
	}
	// 25.00 cash less 5.00 change.
	if got := balanceOf(t, s, ctx, models.AcctCashDrawer); got != 2000 {
		t.Errorf("cash = %s, want 20.00", got)
	}
	assertBooksBalance(t, s, ctx)
}

func TestRefundReversesRevenueTaxAndCost(t *testing.T) {
	s, ctx := newTestStore(t)
	user := testUser(t, s, ctx)
	p := testProduct(t, s, ctx, "item", 1000, 400, 1000, 10)

	cart, _ := s.CurrentCart(ctx, user.ID)
	s.AddToCart(ctx, cart.ID, p.ID, 2, nil)
	result, err := s.Checkout(ctx, cart.ID, user.ID, 0, []Tender{{Method: "cash", Amount: 2200}})
	if err != nil {
		t.Fatalf("checkout: %v", err)
	}

	revenueBefore := balanceOf(t, s, ctx, models.AcctSalesRevenue)
	if _, err := s.RefundSale(ctx, result.Sale.ID, user.ID, 0,
		[]RefundLine{{SaleItemID: result.Sale.Items[0].ID, Qty: 1}}, "cash", "faulty", true); err != nil {
		t.Fatalf("refund: %v", err)
	}

	// One of the two units came back: 10.00 of revenue and 1.00 of tax off.
	if got := balanceOf(t, s, ctx, models.AcctSalesRevenue) - revenueBefore; got != 1000 {
		t.Errorf("revenue moved by %s, want 10.00 back", got)
	}
	if got := balanceOf(t, s, ctx, models.AcctTaxPayable); got != -100 {
		t.Errorf("tax payable = %s, want 1.00 left on one unit", got)
	}
	if got := balanceOf(t, s, ctx, models.AcctCOGS); got != 400 {
		t.Errorf("cost of sales = %s, want 4.00 for the unit still sold", got)
	}
	assertBooksBalance(t, s, ctx)
}

func TestWasteAndCountPostToTheirOwnAccounts(t *testing.T) {
	s, ctx := newTestStore(t)
	user := testUser(t, s, ctx)
	p := testProduct(t, s, ctx, "milk", 200, 100, 0, 20)

	if err := s.AdjustStock(ctx, StockChange{
		ProductID: p.ID, Kind: models.MoveWaste, QtyDelta: -3, UnitCost: p.Cost, UserID: user.ID,
	}); err != nil {
		t.Fatalf("waste: %v", err)
	}
	if got := balanceOf(t, s, ctx, models.AcctWaste); got != 300 {
		t.Errorf("waste = %s, want 3.00", got)
	}

	if _, err := s.CountStock(ctx, p.ID, 15, user.ID, "cycle count"); err != nil {
		t.Fatalf("count: %v", err)
	}
	if got := balanceOf(t, s, ctx, models.AcctStockAdjust); got != 200 {
		t.Errorf("stock adjustments = %s, want 2.00 for the two units missing", got)
	}
	// Opening 20.00, less 3.00 wasted, less 2.00 counted out.
	if got := balanceOf(t, s, ctx, models.AcctInventory); got != 1500 {
		t.Errorf("inventory = %s, want 15.00", got)
	}
	assertBooksBalance(t, s, ctx)
}

func TestGoodsReceiptRaisesAndSettlesAPayable(t *testing.T) {
	s, ctx := newTestStore(t)
	user := testUser(t, s, ctx)
	p := testProduct(t, s, ctx, "chips", 149, 40, 0, 0)

	supplierID, err := s.SaveSupplier(ctx, models.Supplier{Name: "Metro", IsActive: true})
	if err != nil {
		t.Fatalf("supplier: %v", err)
	}
	po, err := s.CreatePurchaseOrder(ctx, supplierID, user.ID, nil, "",
		[]POLine{{ProductID: p.ID, Qty: 100, UnitCost: 40}})
	if err != nil {
		t.Fatalf("purchase order: %v", err)
	}
	if err := s.ReceivePurchaseOrder(ctx, po.ID, user.ID,
		[]ReceiveLine{{ItemID: po.Items[0].ID, Qty: 100, UnitCost: 40}}); err != nil {
		t.Fatalf("receive: %v", err)
	}

	if got := balanceOf(t, s, ctx, models.AcctInventory); got != 4000 {
		t.Errorf("inventory = %s, want 40.00", got)
	}
	if got := balanceOf(t, s, ctx, models.AcctPayable); got != -4000 {
		t.Errorf("payables = %s, want a 40.00 credit", got)
	}
	assertBooksBalance(t, s, ctx)

	invoices, err := s.SupplierInvoices(ctx, "outstanding", 0, 0)
	if err != nil {
		t.Fatalf("invoices: %v", err)
	}
	if len(invoices) != 1 || invoices[0].Total != 4000 {
		t.Fatalf("expected one 40.00 invoice, got %+v", invoices)
	}

	// Part paying leaves the rest outstanding.
	if err := s.PaySupplierInvoice(ctx, invoices[0].ID, 1500, "cash", "", time.Now(), user.ID); err != nil {
		t.Fatalf("pay: %v", err)
	}
	if got := balanceOf(t, s, ctx, models.AcctPayable); got != -2500 {
		t.Errorf("payables after paying = %s, want a 25.00 credit", got)
	}
	assertBooksBalance(t, s, ctx)

	// Overpaying is refused rather than creating a negative debt.
	if err := s.PaySupplierInvoice(ctx, invoices[0].ID, 9999, "cash", "", time.Now(), user.ID); !errors.Is(err, ErrConflict) {
		t.Errorf("overpaying should be refused, got %v", err)
	}

	// Settling the rest closes it.
	if err := s.PaySupplierInvoice(ctx, invoices[0].ID, 2500, "cash", "", time.Now(), user.ID); err != nil {
		t.Fatalf("final payment: %v", err)
	}
	if got := balanceOf(t, s, ctx, models.AcctPayable); got != 0 {
		t.Errorf("payables after settling = %s, want 0", got)
	}
	if remaining, _ := s.SupplierInvoices(ctx, "outstanding", 0, 0); len(remaining) != 0 {
		t.Errorf("expected nothing outstanding, got %d", len(remaining))
	}
	assertBooksBalance(t, s, ctx)
}

func TestExpensePostsToItsAccount(t *testing.T) {
	s, ctx := newTestStore(t)
	user := testUser(t, s, ctx)

	accountList, err := s.ExpenseAccounts(ctx)
	if err != nil {
		t.Fatalf("expense accounts: %v", err)
	}
	var rent models.Account
	for _, a := range accountList {
		if a.Code == "6000" {
			rent = a
		}
	}
	if rent.ID == 0 {
		t.Fatal("the chart has no rent account")
	}

	if _, err := s.RecordExpense(ctx, models.Expense{
		AccountID: rent.ID, Amount: 120000, Method: "cash",
		Memo: "July rent", SpentOn: time.Now(), UserID: user.ID,
	}); err != nil {
		t.Fatalf("record expense: %v", err)
	}

	if got := balanceOf(t, s, ctx, "6000"); got != 120000 {
		t.Errorf("rent = %s, want 1,200.00", got)
	}
	// Paid out of the safe, not the till drawer.
	if got := balanceOf(t, s, ctx, models.AcctCashFloat); got != -120000 {
		t.Errorf("cash float = %s, want a 1,200.00 credit", got)
	}
	assertBooksBalance(t, s, ctx)

	// Cost of sales accounts are posted from stock, so they are not offered
	// here — booking rent against them by hand would double-count.
	for _, a := range accountList {
		if isCostOfSales(a.Code) {
			t.Errorf("%s should not be offered for manual expenses", a.Code)
		}
	}
}

func TestShiftVarianceReachesTheBooks(t *testing.T) {
	s, ctx := newTestStore(t)
	user := testUser(t, s, ctx)
	p := testProduct(t, s, ctx, "item", 500, 200, 0, 10)

	shift, err := s.OpenShift(ctx, user.ID, 10000)
	if err != nil {
		t.Fatalf("open shift: %v", err)
	}
	cart, _ := s.CurrentCart(ctx, user.ID)
	s.AddToCart(ctx, cart.ID, p.ID, 1, nil)
	if _, err := s.Checkout(ctx, cart.ID, user.ID, shift.ID, []Tender{{Method: "cash", Amount: 500}}); err != nil {
		t.Fatalf("checkout: %v", err)
	}

	// The drawer is counted 1.50 light.
	closed, err := s.CloseShift(ctx, shift.ID, 10350, "counted short")
	if err != nil {
		t.Fatalf("close: %v", err)
	}
	if closed.OverShort != -150 {
		t.Fatalf("over/short = %s, want -1.50", closed.OverShort)
	}
	if got := balanceOf(t, s, ctx, models.AcctCashOverShort); got != 150 {
		t.Errorf("cash over and short = %s, want 1.50 booked as a cost", got)
	}
	assertBooksBalance(t, s, ctx)
}

func TestReportsReconcileWithTheLedger(t *testing.T) {
	s, ctx := newTestStore(t)
	user := testUser(t, s, ctx)
	p := testProduct(t, s, ctx, "item", 1000, 600, 0, 50)

	for i := 0; i < 5; i++ {
		cart, _ := s.CurrentCart(ctx, user.ID)
		s.AddToCart(ctx, cart.ID, p.ID, 1, nil)
		if _, err := s.Checkout(ctx, cart.ID, user.ID, 0, []Tender{{Method: "cash", Amount: 1000}}); err != nil {
			t.Fatalf("checkout %d: %v", i, err)
		}
	}

	now := time.Now()
	from := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	to := from.AddDate(0, 0, 1)

	income, err := s.IncomeStatementFor(ctx, from, to)
	if err != nil {
		t.Fatalf("income statement: %v", err)
	}
	if income.TotalRevenue != 5000 {
		t.Errorf("revenue = %s, want 50.00", income.TotalRevenue)
	}
	// Cost of sales includes the 30.00 of goods sold; opening stock is not a cost.
	if income.CostOfSales != 3000 {
		t.Errorf("cost of sales = %s, want 30.00", income.CostOfSales)
	}
	if income.GrossProfit != 2000 {
		t.Errorf("gross profit = %s, want 20.00", income.GrossProfit)
	}

	// The operational report and the ledger must tell the same story.
	totals, err := s.PeriodTotals(ctx, from, to)
	if err != nil {
		t.Fatalf("period totals: %v", err)
	}
	if totals.Sales != income.TotalRevenue {
		t.Errorf("the sales report says %s but the ledger says %s", totals.Sales, income.TotalRevenue)
	}
	if totals.Profit != income.GrossProfit {
		t.Errorf("the sales report says %s profit but the ledger says %s", totals.Profit, income.GrossProfit)
	}

	tb, err := s.TrialBalanceFor(ctx, from, to)
	if err != nil {
		t.Fatalf("trial balance: %v", err)
	}
	if !tb.IsBalanced() {
		t.Errorf("the trial balance is out by %s", tb.Difference())
	}
	assertBooksBalance(t, s, ctx)
}
