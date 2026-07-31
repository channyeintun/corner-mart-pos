package store

import (
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/channyeintun/pos/internal/models"
	"github.com/channyeintun/pos/internal/money"
)

// The till has no explicit idempotency keys. Its barriers are the state the
// operation is about to change: a basket must still be held to be checked out,
// a line must still have unrefunded units, an invoice must still have an
// outstanding balance. That only works if the check and the write are one
// atomic step — the whole point of the pattern — so these tests hammer each
// barrier concurrently rather than trusting that they are.
//
// A double-clicked Pay button and a retried request are the same thing here.

func TestCheckoutHappensExactlyOnceUnderConcurrency(t *testing.T) {
	s, ctx := newTestStore(t)
	user := testUser(t, s, ctx)
	p := testProduct(t, s, ctx, "item", 500, 200, 0, 100)

	cart, err := s.CurrentCart(ctx, user.ID)
	if err != nil {
		t.Fatalf("cart: %v", err)
	}
	if err := s.AddToCart(ctx, cart.ID, p.ID, 3, nil); err != nil {
		t.Fatalf("add: %v", err)
	}

	const attempts = 12
	var (
		wg        sync.WaitGroup
		mu        sync.Mutex
		succeeded int
		conflicts int
		other     []error
	)
	start := make(chan struct{})

	for i := 0; i < attempts; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start // line them all up so they genuinely race
			_, err := s.Checkout(ctx, cart.ID, user.ID, 0, []Tender{{Method: "cash", Amount: 5000}})
			mu.Lock()
			defer mu.Unlock()
			switch {
			case err == nil:
				succeeded++
			case errors.Is(err, ErrConflict):
				conflicts++
			default:
				other = append(other, err)
			}
		}()
	}
	close(start)
	wg.Wait()

	if len(other) > 0 {
		t.Fatalf("unexpected errors: %v", other)
	}
	if succeeded != 1 {
		t.Errorf("%d checkouts succeeded, want exactly 1", succeeded)
	}
	if conflicts != attempts-1 {
		t.Errorf("%d were refused, want %d", conflicts, attempts-1)
	}

	// The effects happened once each, not once per attempt.
	sales, err := s.Sales(ctx, SaleFilter{Limit: 100})
	if err != nil {
		t.Fatalf("sales: %v", err)
	}
	if len(sales) != 1 {
		t.Errorf("%d sales recorded, want 1", len(sales))
	}
	after, _ := s.Product(ctx, p.ID)
	if after.StockQty != 97 {
		t.Errorf("stock = %g, want 97 — the three units left the shelf once", after.StockQty)
	}

	entries, err := s.Journal(ctx, JournalFilter{SourceType: models.SourceSale, Limit: 100})
	if err != nil {
		t.Fatalf("journal: %v", err)
	}
	if len(entries) != 1 {
		t.Errorf("%d journal entries for the sale, want 1", len(entries))
	}
	assertBooksBalance(t, s, ctx)
}

func TestRefundCannotExceedWhatWasSoldUnderConcurrency(t *testing.T) {
	s, ctx := newTestStore(t)
	user := testUser(t, s, ctx)
	p := testProduct(t, s, ctx, "item", 1000, 400, 0, 50)

	cart, _ := s.CurrentCart(ctx, user.ID)
	if err := s.AddToCart(ctx, cart.ID, p.ID, 2, nil); err != nil {
		t.Fatalf("add: %v", err)
	}
	result, err := s.Checkout(ctx, cart.ID, user.ID, 0, []Tender{{Method: "cash", Amount: 2000}})
	if err != nil {
		t.Fatalf("checkout: %v", err)
	}
	itemID := result.Sale.Items[0].ID

	// Ten racing attempts to refund two units each, against a sale of two.
	const attempts = 10
	var (
		wg        sync.WaitGroup
		mu        sync.Mutex
		refunded  money.Amount
		succeeded int
	)
	start := make(chan struct{})

	for i := 0; i < attempts; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			r, err := s.RefundSale(ctx, result.Sale.ID, user.ID, 0,
				[]RefundLine{{SaleItemID: itemID, Qty: 2}}, "cash", "race", true)
			mu.Lock()
			defer mu.Unlock()
			if err == nil {
				succeeded++
				refunded += r.Total
			}
		}()
	}
	close(start)
	wg.Wait()

	if succeeded != 1 {
		t.Errorf("%d refunds went through, want exactly 1", succeeded)
	}
	if refunded > result.Sale.Total {
		t.Errorf("refunded %s against a sale of %s — money was invented",
			refunded, result.Sale.Total)
	}

	sale, _ := s.Sale(ctx, result.Sale.ID)
	if sale.Refunded > sale.Total {
		t.Errorf("the sale says %s refunded of %s", sale.Refunded, sale.Total)
	}
	for _, item := range sale.Items {
		if item.RefundedQty > item.Qty {
			t.Errorf("%s: %g units refunded of %g sold", item.Name, item.RefundedQty, item.Qty)
		}
	}
	// The stock returned once, not ten times.
	after, _ := s.Product(ctx, p.ID)
	if after.StockQty != 50 {
		t.Errorf("stock = %g, want the original 50 back exactly once", after.StockQty)
	}
	assertBooksBalance(t, s, ctx)
}

func TestSupplierCannotBePaidTwiceUnderConcurrency(t *testing.T) {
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
	invoices, _ := s.SupplierInvoices(ctx, "outstanding", 0, 0)
	if len(invoices) != 1 {
		t.Fatalf("expected one invoice, got %d", len(invoices))
	}
	invoice := invoices[0]

	// Everyone tries to settle the whole invoice at once.
	const attempts = 10
	var (
		wg        sync.WaitGroup
		mu        sync.Mutex
		succeeded int
	)
	start := make(chan struct{})

	for i := 0; i < attempts; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			err := s.PaySupplierInvoice(ctx, invoice.ID, invoice.Total, "cash", "", time.Now(), user.ID)
			mu.Lock()
			defer mu.Unlock()
			if err == nil {
				succeeded++
			}
		}()
	}
	close(start)
	wg.Wait()

	if succeeded != 1 {
		t.Errorf("%d payments went through, want exactly 1", succeeded)
	}
	settled, err := s.SupplierInvoice(ctx, invoice.ID)
	if err != nil {
		t.Fatalf("reload invoice: %v", err)
	}
	if settled.Paid != settled.Total {
		t.Errorf("paid %s of %s", settled.Paid, settled.Total)
	}
	if settled.Outstanding() < 0 {
		t.Errorf("the invoice is overpaid by %s", -settled.Outstanding())
	}
	if got := balanceOf(t, s, ctx, models.AcctPayable); got != 0 {
		t.Errorf("payables = %s, want 0 — paying twice would push it negative", got)
	}
	assertBooksBalance(t, s, ctx)
}

func TestConcurrentSalesOfTheSameProductAllLand(t *testing.T) {
	s, ctx := newTestStore(t)
	p := testProduct(t, s, ctx, "cola", 199, 68, 825, 500)

	// Several tills, each with its own basket, selling the same product at
	// once. Unlike the cases above these are all genuine, so every one must
	// succeed and the shelf must come down by exactly the total sold.
	const tills = 8
	users := make([]models.User, tills)
	for i := range users {
		u, err := s.CreateUser(ctx, NewUser{
			Name: "Till", Username: "till" + string(rune('a'+i)),
			Role: models.RoleCashier, PIN: "123" + string(rune('0'+i)), IsActive: true,
		})
		if err != nil {
			t.Fatalf("user %d: %v", i, err)
		}
		users[i] = u
	}

	var (
		wg     sync.WaitGroup
		mu     sync.Mutex
		errs   []error
		posted int
	)
	start := make(chan struct{})

	for _, u := range users {
		wg.Add(1)
		go func(u models.User) {
			defer wg.Done()
			<-start
			cart, err := s.CurrentCart(ctx, u.ID)
			if err == nil {
				err = s.AddToCart(ctx, cart.ID, p.ID, 2, nil)
			}
			if err == nil {
				_, err = s.Checkout(ctx, cart.ID, u.ID, 0, []Tender{{Method: "cash", Amount: 1000}})
			}
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				errs = append(errs, err)
			} else {
				posted++
			}
		}(u)
	}
	close(start)
	wg.Wait()

	if len(errs) > 0 {
		t.Fatalf("genuine concurrent sales failed: %v", errs)
	}
	if posted != tills {
		t.Errorf("%d sales completed, want %d", posted, tills)
	}
	after, _ := s.Product(ctx, p.ID)
	if want := float64(500 - tills*2); after.StockQty != want {
		t.Errorf("stock = %g, want %g", after.StockQty, want)
	}

	// Replaying the movement ledger must land on the same figure the product
	// carries — the cached quantity survived the contention.
	moves, err := s.StockMovements(ctx, MovementFilter{ProductID: p.ID, Limit: 1000})
	if err != nil {
		t.Fatalf("movements: %v", err)
	}
	var replay float64
	for _, m := range moves {
		replay += m.QtyDelta
	}
	if replay != after.StockQty {
		t.Errorf("the ledger replays to %g but the product holds %g", replay, after.StockQty)
	}
	assertBooksBalance(t, s, ctx)
}

func TestStockIsAllowedToGoNegative(t *testing.T) {
	s, ctx := newTestStore(t)
	user := testUser(t, s, ctx)
	p := testProduct(t, s, ctx, "item", 500, 200, 0, 1)

	// The shop floor can force this: a miscount, theft, or a delivery booked
	// late. A database constraint forbidding it would make the till refuse a
	// sale that physically happened, or clamp the figure and lose the evidence.
	// So it is representable, and the health sweep is what surfaces it.
	cart, _ := s.CurrentCart(ctx, user.ID)
	if err := s.AddToCart(ctx, cart.ID, p.ID, 5, nil); err != nil {
		t.Fatalf("add: %v", err)
	}
	if _, err := s.Checkout(ctx, cart.ID, user.ID, 0, []Tender{{Method: "cash", Amount: 2500}}); err != nil {
		t.Fatalf("selling more than the shelf holds should be allowed: %v", err)
	}

	after, _ := s.Product(ctx, p.ID)
	if after.StockQty != -4 {
		t.Errorf("stock = %g, want -4 recorded honestly rather than clamped to 0", after.StockQty)
	}
	// And the ledger still agrees with it, negative and all.
	assertBooksBalance(t, s, ctx)
}
