package store

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/channyeintun/pos/internal/database"
	"github.com/channyeintun/pos/internal/models"
	"github.com/channyeintun/pos/internal/money"
)

// newTestStore builds an empty store on a throwaway database file.
func newTestStore(t *testing.T) (*Store, context.Context) {
	t.Helper()
	ctx := context.Background()
	db, err := database.Open(ctx, filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("open database: %v", err)
	}
	t.Cleanup(func() { db.Close() })
	InvalidateSettings()
	t.Cleanup(InvalidateSettings)
	return New(db), ctx
}

// testUser creates a cashier to attribute activity to.
func testUser(t *testing.T, s *Store, ctx context.Context) models.User {
	t.Helper()
	u, err := s.CreateUser(ctx, NewUser{
		Name: "Test Cashier", Username: "test", Role: models.RoleCashier,
		PIN: "1234", IsActive: true,
	})
	if err != nil {
		t.Fatalf("create user: %v", err)
	}
	return u
}

// testProduct adds a stocked product at the given price and tax rate.
func testProduct(t *testing.T, s *Store, ctx context.Context, name string, price money.Amount, cost money.Amount, rateBP int64, stock float64) models.Product {
	t.Helper()

	var taxID int64
	rates, err := s.TaxRates(ctx)
	if err != nil {
		t.Fatalf("tax rates: %v", err)
	}
	for _, r := range rates {
		if r.RateBP == rateBP {
			taxID = r.ID
		}
	}
	if taxID == 0 {
		taxID, err = s.SaveTaxRate(ctx, models.TaxRate{Name: name + " rate", RateBP: rateBP})
		if err != nil {
			t.Fatalf("save tax rate: %v", err)
		}
	}

	id, err := s.SaveProduct(ctx, models.Product{
		SKU: "SKU-" + name, Barcode: "BC-" + name, Name: name,
		Price: price, Cost: cost, TaxRateID: taxID, Unit: "ea",
		TrackStock: true, IsActive: true, ReorderLevel: 5,
	})
	if err != nil {
		t.Fatalf("save product %s: %v", name, err)
	}
	if stock != 0 {
		err = s.AdjustStock(ctx, StockChange{
			ProductID: id, Kind: models.MoveReceive, QtyDelta: stock, UnitCost: cost,
		})
		if err != nil {
			t.Fatalf("stock %s: %v", name, err)
		}
	}
	p, err := s.Product(ctx, id)
	if err != nil {
		t.Fatalf("load product %s: %v", name, err)
	}
	return p
}

func TestCartTotalsTaxExclusive(t *testing.T) {
	s, ctx := newTestStore(t)
	user := testUser(t, s, ctx)
	cola := testProduct(t, s, ctx, "cola", 199, 68, 825, 50)
	water := testProduct(t, s, ctx, "water", 129, 24, 0, 50)

	cart, err := s.CurrentCart(ctx, user.ID)
	if err != nil {
		t.Fatalf("cart: %v", err)
	}
	if err := s.AddToCart(ctx, cart.ID, cola.ID, 2, nil); err != nil {
		t.Fatalf("add cola: %v", err)
	}
	if err := s.AddToCart(ctx, cart.ID, water.ID, 1, nil); err != nil {
		t.Fatalf("add water: %v", err)
	}

	cart, err = s.Sale(ctx, cart.ID)
	if err != nil {
		t.Fatalf("reload cart: %v", err)
	}

	// 2 x 1.99 = 3.98 taxed at 8.25% -> 0.33; 1.29 zero-rated.
	if cart.Subtotal != 527 {
		t.Errorf("subtotal = %s, want 5.27", cart.Subtotal)
	}
	if cart.Tax != 33 {
		t.Errorf("tax = %s, want 0.33", cart.Tax)
	}
	if cart.Total != 560 {
		t.Errorf("total = %s, want 5.60", cart.Total)
	}
	if len(cart.Items) != 2 {
		t.Fatalf("expected 2 lines, got %d", len(cart.Items))
	}

	// Scanning the same item again merges into its line rather than adding one.
	if err := s.AddToCart(ctx, cart.ID, cola.ID, 1, nil); err != nil {
		t.Fatalf("add cola again: %v", err)
	}
	cart, _ = s.Sale(ctx, cart.ID)
	if len(cart.Items) != 2 {
		t.Errorf("re-scanning should merge, got %d lines", len(cart.Items))
	}
	if cart.ItemCount() != 4 {
		t.Errorf("item count = %g, want 4", cart.ItemCount())
	}
}

func TestCartTotalsTaxInclusive(t *testing.T) {
	s, ctx := newTestStore(t)
	if err := s.SaveSettings(ctx, map[string]string{KeyTaxInclusive: "true"}); err != nil {
		t.Fatalf("settings: %v", err)
	}
	user := testUser(t, s, ctx)
	beer := testProduct(t, s, ctx, "beer", 1000, 400, 2000, 20)

	cart, _ := s.CurrentCart(ctx, user.ID)
	if err := s.AddToCart(ctx, cart.ID, beer.ID, 1, nil); err != nil {
		t.Fatalf("add: %v", err)
	}
	cart, _ = s.Sale(ctx, cart.ID)

	// The shelf price is what the customer pays; tax comes out of it.
	if cart.Total != 1000 {
		t.Errorf("total = %s, want 10.00", cart.Total)
	}
	if cart.Tax != 167 {
		t.Errorf("tax = %s, want 1.67", cart.Tax)
	}
}

func TestBasketDiscountSpreadsAcrossLines(t *testing.T) {
	s, ctx := newTestStore(t)
	user := testUser(t, s, ctx)
	a := testProduct(t, s, ctx, "a", 333, 100, 0, 50)
	b := testProduct(t, s, ctx, "b", 667, 200, 0, 50)

	cart, _ := s.CurrentCart(ctx, user.ID)
	s.AddToCart(ctx, cart.ID, a.ID, 1, nil)
	s.AddToCart(ctx, cart.ID, b.ID, 1, nil)

	// A 1.00 discount on a 10.00 basket must leave the lines summing to 9.00
	// exactly, whatever the proportional split rounds to.
	if err := s.SetCartDiscount(ctx, cart.ID, 100); err != nil {
		t.Fatalf("discount: %v", err)
	}
	cart, _ = s.Sale(ctx, cart.ID)

	if cart.Total != 900 {
		t.Errorf("total = %s, want 9.00", cart.Total)
	}
	var lines money.Amount
	for _, item := range cart.Items {
		lines += item.Total
	}
	if lines != cart.Total {
		t.Errorf("line totals sum to %s but the basket says %s", lines, cart.Total)
	}
}

// sales.discount_cents is what the totals calculation produces — line
// discounts plus the basket one. It must never be read back as the basket
// discount, or every later edit takes the line discounts off again.
func TestDiscountsAreNotTakenOffTwice(t *testing.T) {
	s, ctx := newTestStore(t)
	user := testUser(t, s, ctx)
	p := testProduct(t, s, ctx, "item", 1000, 400, 0, 50)

	cart, _ := s.CurrentCart(ctx, user.ID)
	if err := s.AddToCart(ctx, cart.ID, p.ID, 2, nil); err != nil {
		t.Fatalf("add: %v", err)
	}
	item := func() models.SaleItem {
		sale, _ := s.Sale(ctx, cart.ID)
		return sale.Items[0]
	}

	if err := s.SetCartLineDiscount(ctx, cart.ID, item().ID, 500); err != nil {
		t.Fatalf("line discount: %v", err)
	}
	sale, _ := s.Sale(ctx, cart.ID)
	if sale.Total != 1500 {
		t.Fatalf("total = %s, want 15.00 (20.00 less a 5.00 line discount)", sale.Total)
	}

	// Nudging the quantity recalculates everything. The 5.00 must come off
	// once, not once as a line discount and again as a basket one.
	if err := s.SetCartLineQty(ctx, cart.ID, item().ID, 2); err != nil {
		t.Fatalf("set qty: %v", err)
	}
	if sale, _ = s.Sale(ctx, cart.ID); sale.Total != 1500 {
		t.Errorf("total = %s after touching the line, want 15.00 — the discount was applied twice", sale.Total)
	}

	// A real basket discount still stacks on top of the line one, once each.
	if err := s.SetCartDiscount(ctx, cart.ID, 300); err != nil {
		t.Fatalf("basket discount: %v", err)
	}
	if sale, _ = s.Sale(ctx, cart.ID); sale.Total != 1200 {
		t.Errorf("total = %s, want 12.00", sale.Total)
	}
	if sale.Discount != 800 {
		t.Errorf("discount = %s, want 8.00 — the line and basket parts together", sale.Discount)
	}
	// And it survives another recalculation unchanged.
	if err := s.SetCartLineQty(ctx, cart.ID, item().ID, 2); err != nil {
		t.Fatalf("set qty again: %v", err)
	}
	if sale, _ = s.Sale(ctx, cart.ID); sale.Total != 1200 || sale.Discount != 800 {
		t.Errorf("total %s discount %s after a second recalculation, want 12.00 and 8.00",
			sale.Total, sale.Discount)
	}
}

func TestCheckoutRequiresFullPayment(t *testing.T) {
	s, ctx := newTestStore(t)
	user := testUser(t, s, ctx)
	p := testProduct(t, s, ctx, "item", 500, 200, 0, 10)

	cart, _ := s.CurrentCart(ctx, user.ID)
	s.AddToCart(ctx, cart.ID, p.ID, 1, nil)

	_, err := s.Checkout(ctx, cart.ID, user.ID, 0, []Tender{{Method: "cash", Amount: 400}})
	if !errors.Is(err, ErrConflict) {
		t.Fatalf("underpayment should be rejected, got %v", err)
	}

	// A card cannot overpay, because change only comes out of the drawer.
	_, err = s.Checkout(ctx, cart.ID, user.ID, 0, []Tender{{Method: "card", Amount: 600}})
	if !errors.Is(err, ErrConflict) {
		t.Fatalf("card overpayment should be rejected, got %v", err)
	}

	result, err := s.Checkout(ctx, cart.ID, user.ID, 0, []Tender{{Method: "cash", Amount: 1000}})
	if err != nil {
		t.Fatalf("checkout: %v", err)
	}
	if result.Change != 500 {
		t.Errorf("change = %s, want 5.00", result.Change)
	}
	if result.Sale.Status != models.SaleCompleted {
		t.Errorf("status = %s, want completed", result.Sale.Status)
	}
	if result.Sale.ReceiptNo == "" || result.Sale.ReceiptNo[:1] == "T" {
		t.Errorf("receipt number %q was never assigned", result.Sale.ReceiptNo)
	}

	// Stock came off the shelf and the ledger explains it.
	after, _ := s.Product(ctx, p.ID)
	if after.StockQty != 9 {
		t.Errorf("stock = %g, want 9", after.StockQty)
	}
	moves, err := s.StockMovements(ctx, MovementFilter{ProductID: p.ID})
	if err != nil {
		t.Fatalf("movements: %v", err)
	}
	if len(moves) != 2 || moves[0].Kind != models.MoveSale || moves[0].BalanceAfter != 9 {
		t.Errorf("ledger did not record the sale correctly: %+v", moves)
	}

	// A completed sale can never be edited again.
	if err := s.AddToCart(ctx, cart.ID, p.ID, 1, nil); !errors.Is(err, ErrConflict) {
		t.Errorf("editing a completed sale should be rejected, got %v", err)
	}
}

func TestSplitPayment(t *testing.T) {
	s, ctx := newTestStore(t)
	user := testUser(t, s, ctx)
	p := testProduct(t, s, ctx, "item", 1843, 900, 0, 10)

	cart, _ := s.CurrentCart(ctx, user.ID)
	s.AddToCart(ctx, cart.ID, p.ID, 1, nil)

	result, err := s.Checkout(ctx, cart.ID, user.ID, 0, []Tender{
		{Method: "card", Amount: 850},
		{Method: "cash", Amount: 1000},
	})
	if err != nil {
		t.Fatalf("split checkout: %v", err)
	}
	if result.Change != 7 {
		t.Errorf("change = %s, want 0.07", result.Change)
	}
	if len(result.Sale.Payments) != 2 {
		t.Errorf("expected 2 payments, got %d", len(result.Sale.Payments))
	}
}

func TestRefundRestoresStockAndClosesTheSale(t *testing.T) {
	s, ctx := newTestStore(t)
	user := testUser(t, s, ctx)
	p := testProduct(t, s, ctx, "item", 500, 200, 1000, 10)

	cart, _ := s.CurrentCart(ctx, user.ID)
	s.AddToCart(ctx, cart.ID, p.ID, 2, nil)
	result, err := s.Checkout(ctx, cart.ID, user.ID, 0, []Tender{{Method: "cash", Amount: 1100}})
	if err != nil {
		t.Fatalf("checkout: %v", err)
	}
	sale := result.Sale
	if sale.Total != 1100 { // 10.00 net + 10% tax
		t.Fatalf("total = %s, want 11.00", sale.Total)
	}

	// Refund one of the two units.
	refund, err := s.RefundSale(ctx, sale.ID, user.ID, 0,
		[]RefundLine{{SaleItemID: sale.Items[0].ID, Qty: 1}}, "cash", "faulty", true)
	if err != nil {
		t.Fatalf("refund: %v", err)
	}
	if refund.Total != 550 {
		t.Errorf("refund total = %s, want 5.50 (the unit price with its tax)", refund.Total)
	}

	sale, _ = s.Sale(ctx, sale.ID)
	if sale.Status != models.SalePartialRefund {
		t.Errorf("status = %s, want partial_refund", sale.Status)
	}
	after, _ := s.Product(ctx, p.ID)
	if after.StockQty != 9 {
		t.Errorf("stock = %g, want 9 after restocking one unit", after.StockQty)
	}

	// Refunding more than remains is refused.
	_, err = s.RefundSale(ctx, sale.ID, user.ID, 0,
		[]RefundLine{{SaleItemID: sale.Items[0].ID, Qty: 2}}, "cash", "", true)
	if !errors.Is(err, ErrConflict) {
		t.Fatalf("over-refund should be rejected, got %v", err)
	}

	// The second unit closes it out.
	if _, err := s.RefundSale(ctx, sale.ID, user.ID, 0,
		[]RefundLine{{SaleItemID: sale.Items[0].ID, Qty: 1}}, "cash", "", true); err != nil {
		t.Fatalf("second refund: %v", err)
	}
	sale, _ = s.Sale(ctx, sale.ID)
	if sale.Status != models.SaleRefunded {
		t.Errorf("status = %s, want refunded", sale.Status)
	}
	if sale.Refunded != sale.Total {
		t.Errorf("refunded %s of a %s sale", sale.Refunded, sale.Total)
	}
}

func TestVoidReturnsEverythingToStock(t *testing.T) {
	s, ctx := newTestStore(t)
	user := testUser(t, s, ctx)
	p := testProduct(t, s, ctx, "item", 500, 200, 0, 10)

	cart, _ := s.CurrentCart(ctx, user.ID)
	s.AddToCart(ctx, cart.ID, p.ID, 3, nil)
	result, _ := s.Checkout(ctx, cart.ID, user.ID, 0, []Tender{{Method: "cash", Amount: 1500}})

	if err := s.VoidSale(ctx, result.Sale.ID, user.ID, "rang up twice"); err != nil {
		t.Fatalf("void: %v", err)
	}
	after, _ := s.Product(ctx, p.ID)
	if after.StockQty != 10 {
		t.Errorf("stock = %g, want the original 10 back", after.StockQty)
	}
	sale, _ := s.Sale(ctx, result.Sale.ID)
	if sale.Status != models.SaleVoided {
		t.Errorf("status = %s, want voided", sale.Status)
	}

	// Voiding twice must not double-credit the shelf.
	if err := s.VoidSale(ctx, sale.ID, user.ID, "again"); !errors.Is(err, ErrConflict) {
		t.Errorf("second void should be rejected, got %v", err)
	}
}

func TestHoldAndResume(t *testing.T) {
	s, ctx := newTestStore(t)
	user := testUser(t, s, ctx)
	p := testProduct(t, s, ctx, "item", 500, 200, 0, 10)

	cart, _ := s.CurrentCart(ctx, user.ID)
	s.AddToCart(ctx, cart.ID, p.ID, 1, nil)
	if err := s.HoldCart(ctx, cart.ID, "beer run"); err != nil {
		t.Fatalf("hold: %v", err)
	}

	held, err := s.HeldSales(ctx)
	if err != nil {
		t.Fatalf("held: %v", err)
	}
	if len(held) != 1 || held[0].HoldLabel != "beer run" {
		t.Fatalf("expected one held sale labelled 'beer run', got %+v", held)
	}

	// The cashier now gets a fresh, empty basket.
	next, _ := s.CurrentCart(ctx, user.ID)
	if next.ID == cart.ID || len(next.Items) != 0 {
		t.Errorf("holding should hand back an empty basket, got %+v", next)
	}

	if err := s.ResumeCart(ctx, user.ID, cart.ID); err != nil {
		t.Fatalf("resume: %v", err)
	}
	back, _ := s.CurrentCart(ctx, user.ID)
	if back.ID != cart.ID || len(back.Items) != 1 {
		t.Errorf("resume did not bring the basket back, got %+v", back)
	}
	// The empty basket it replaced was discarded rather than left lying around.
	if held, _ := s.HeldSales(ctx); len(held) != 0 {
		t.Errorf("expected no held sales after resuming, got %d", len(held))
	}

	// An empty basket cannot be held.
	if err := s.ClearCart(ctx, back.ID); err != nil {
		t.Fatalf("clear: %v", err)
	}
	if err := s.HoldCart(ctx, back.ID, "empty"); !errors.Is(err, ErrConflict) {
		t.Errorf("holding an empty basket should be rejected, got %v", err)
	}
}

func TestShiftReconciliation(t *testing.T) {
	s, ctx := newTestStore(t)
	user := testUser(t, s, ctx)
	p := testProduct(t, s, ctx, "item", 500, 200, 0, 10)

	shift, err := s.OpenShift(ctx, user.ID, 10000)
	if err != nil {
		t.Fatalf("open shift: %v", err)
	}

	cart, _ := s.CurrentCart(ctx, user.ID)
	s.AddToCart(ctx, cart.ID, p.ID, 1, nil)
	// Pay 10.00 for a 5.00 item: 5.00 change leaves the drawer.
	if _, err := s.Checkout(ctx, cart.ID, user.ID, shift.ID, []Tender{{Method: "cash", Amount: 1000}}); err != nil {
		t.Fatalf("checkout: %v", err)
	}
	if err := s.RecordCash(ctx, shift.ID, user.ID, "in", 2000, "change from the bank"); err != nil {
		t.Fatalf("cash in: %v", err)
	}
	if err := s.RecordCash(ctx, shift.ID, user.ID, "out", 500, "window cleaner"); err != nil {
		t.Fatalf("cash out: %v", err)
	}

	shift, err = s.Shift(ctx, shift.ID)
	if err != nil {
		t.Fatalf("load shift: %v", err)
	}
	// 100 float + 5 taken + 20 in - 5 out = 120.00.
	if shift.ExpectedCash != 12000 {
		t.Errorf("expected cash = %s, want 120.00", shift.ExpectedCash)
	}

	closed, err := s.CloseShift(ctx, shift.ID, 11950, "one short")
	if err != nil {
		t.Fatalf("close: %v", err)
	}
	if closed.OverShort != -50 {
		t.Errorf("over/short = %s, want -0.50", closed.OverShort)
	}
	if closed.Status != "closed" {
		t.Errorf("status = %s, want closed", closed.Status)
	}
	if _, err := s.CloseShift(ctx, shift.ID, 12000, ""); !errors.Is(err, ErrConflict) {
		t.Errorf("closing twice should be rejected, got %v", err)
	}
}

func TestBarcodeLookup(t *testing.T) {
	s, ctx := newTestStore(t)
	p := testProduct(t, s, ctx, "lager", 279, 105, 825, 100)

	got, qty, err := s.ProductByBarcode(ctx, "BC-lager")
	if err != nil || got.ID != p.ID || qty != 1 {
		t.Fatalf("primary barcode lookup failed: %v %v %v", got.ID, qty, err)
	}

	// A pack barcode resolves to the same product with its multiplier.
	if err := s.AddProductBarcode(ctx, ProductBarcode{ProductID: p.ID, Barcode: "BC-lager-6", Qty: 6, Label: "6-pack"}); err != nil {
		t.Fatalf("add pack barcode: %v", err)
	}
	got, qty, err = s.ProductByBarcode(ctx, "BC-lager-6")
	if err != nil || got.ID != p.ID || qty != 6 {
		t.Fatalf("pack barcode lookup failed: id=%d qty=%v err=%v", got.ID, qty, err)
	}

	// The SKU is the last resort, so a clerk can type it in.
	if got, _, err = s.ProductByBarcode(ctx, "sku-lager"); err != nil || got.ID != p.ID {
		t.Fatalf("SKU lookup failed: %v", err)
	}

	if _, _, err = s.ProductByBarcode(ctx, "nothing"); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown code should report not found, got %v", err)
	}
}

func TestStockLedgerBalances(t *testing.T) {
	s, ctx := newTestStore(t)
	user := testUser(t, s, ctx)
	p := testProduct(t, s, ctx, "milk", 219, 88, 0, 20)

	if err := s.AdjustStock(ctx, StockChange{
		ProductID: p.ID, Kind: models.MoveWaste, QtyDelta: -3, UnitCost: p.Cost, UserID: user.ID,
	}); err != nil {
		t.Fatalf("waste: %v", err)
	}
	delta, err := s.CountStock(ctx, p.ID, 15, user.ID, "cycle count")
	if err != nil {
		t.Fatalf("count: %v", err)
	}
	if delta != -2 {
		t.Errorf("count delta = %g, want -2", delta)
	}

	after, _ := s.Product(ctx, p.ID)
	if after.StockQty != 15 {
		t.Errorf("stock = %g, want 15", after.StockQty)
	}

	// Replaying the ledger must land on the same balance the product carries.
	moves, err := s.StockMovements(ctx, MovementFilter{ProductID: p.ID})
	if err != nil {
		t.Fatalf("movements: %v", err)
	}
	var replay float64
	for _, m := range moves {
		replay += m.QtyDelta
	}
	if replay != after.StockQty {
		t.Errorf("ledger replays to %g but the product holds %g", replay, after.StockQty)
	}
	if moves[0].BalanceAfter != after.StockQty {
		t.Errorf("newest movement says %g, product says %g", moves[0].BalanceAfter, after.StockQty)
	}
}

func TestPurchaseOrderReceiving(t *testing.T) {
	s, ctx := newTestStore(t)
	user := testUser(t, s, ctx)
	p := testProduct(t, s, ctx, "chips", 149, 38, 825, 4)

	supplierID, err := s.SaveSupplier(ctx, models.Supplier{Name: "Metro", IsActive: true})
	if err != nil {
		t.Fatalf("supplier: %v", err)
	}
	po, err := s.CreatePurchaseOrder(ctx, supplierID, user.ID, nil, "",
		[]POLine{{ProductID: p.ID, Qty: 24, UnitCost: 40}})
	if err != nil {
		t.Fatalf("create po: %v", err)
	}
	if po.Total != 960 {
		t.Errorf("po total = %s, want 9.60", po.Total)
	}

	// A partial delivery leaves the order open and tops up the shelf.
	if err := s.ReceivePurchaseOrder(ctx, po.ID, user.ID,
		[]ReceiveLine{{ItemID: po.Items[0].ID, Qty: 10, UnitCost: 42}}); err != nil {
		t.Fatalf("receive: %v", err)
	}
	po, _ = s.PurchaseOrder(ctx, po.ID)
	if po.Status != "partial" {
		t.Errorf("status = %s, want partial", po.Status)
	}
	after, _ := s.Product(ctx, p.ID)
	if after.StockQty != 14 {
		t.Errorf("stock = %g, want 14", after.StockQty)
	}
	// The invoice price becomes the product's cost.
	if after.Cost != 42 {
		t.Errorf("cost = %s, want 0.42 from the invoice", after.Cost)
	}

	// The rest closes the order.
	if err := s.ReceivePurchaseOrder(ctx, po.ID, user.ID,
		[]ReceiveLine{{ItemID: po.Items[0].ID, Qty: 14, UnitCost: 42}}); err != nil {
		t.Fatalf("receive rest: %v", err)
	}
	po, _ = s.PurchaseOrder(ctx, po.ID)
	if po.Status != "received" {
		t.Errorf("status = %s, want received", po.Status)
	}
	if err := s.ReceivePurchaseOrder(ctx, po.ID, user.ID,
		[]ReceiveLine{{ItemID: po.Items[0].ID, Qty: 1}}); !errors.Is(err, ErrConflict) {
		t.Errorf("receiving a closed order should be rejected, got %v", err)
	}
}

func TestAuthentication(t *testing.T) {
	s, ctx := newTestStore(t)
	user, err := s.CreateUser(ctx, NewUser{
		Name: "Ann Lee", Username: "ann", Role: models.RoleManager,
		Password: "correct horse", PIN: "4242", IsActive: true,
	})
	if err != nil {
		t.Fatalf("create user: %v", err)
	}

	if got, err := s.AuthenticatePassword(ctx, "ann", "correct horse"); err != nil || got.ID != user.ID {
		t.Errorf("password sign-in failed: %v", err)
	}
	if _, err := s.AuthenticatePassword(ctx, "ann", "wrong"); !errors.Is(err, ErrForbidden) {
		t.Errorf("wrong password should be refused, got %v", err)
	}
	if _, err := s.AuthenticatePassword(ctx, "nobody", "correct horse"); !errors.Is(err, ErrForbidden) {
		t.Errorf("unknown user should be refused, got %v", err)
	}
	if got, err := s.AuthenticatePIN(ctx, "4242"); err != nil || got.ID != user.ID {
		t.Errorf("PIN sign-in failed: %v", err)
	}
	if _, err := s.AuthenticatePIN(ctx, "0000"); !errors.Is(err, ErrForbidden) {
		t.Errorf("wrong PIN should be refused, got %v", err)
	}

	// A deactivated account cannot sign in at all.
	if err := s.SetUserActive(ctx, user.ID, false); err != nil {
		t.Fatalf("deactivate: %v", err)
	}
	if _, err := s.AuthenticatePIN(ctx, "4242"); !errors.Is(err, ErrForbidden) {
		t.Errorf("deactivated account should be refused, got %v", err)
	}

	// PINs must be four to eight digits.
	if _, err := s.CreateUser(ctx, NewUser{
		Name: "Short", Username: "short", Role: models.RoleCashier, PIN: "12", IsActive: true,
	}); !errors.Is(err, ErrConflict) {
		t.Errorf("a two-digit PIN should be refused, got %v", err)
	}
}

func TestSessions(t *testing.T) {
	s, ctx := newTestStore(t)
	user := testUser(t, s, ctx)

	token, err := s.CreateSession(ctx, user.ID, time.Hour)
	if err != nil {
		t.Fatalf("create session: %v", err)
	}
	if got, err := s.SessionUser(ctx, token); err != nil || got.ID != user.ID {
		t.Errorf("session lookup failed: %v", err)
	}
	if err := s.DeleteSession(ctx, token); err != nil {
		t.Fatalf("delete session: %v", err)
	}
	if _, err := s.SessionUser(ctx, token); !errors.Is(err, ErrNotFound) {
		t.Errorf("deleted session should not resolve, got %v", err)
	}

	// An expired token is refused even before the purge runs.
	expired, _ := s.CreateSession(ctx, user.ID, -time.Second)
	if _, err := s.SessionUser(ctx, expired); !errors.Is(err, ErrNotFound) {
		t.Errorf("expired session should not resolve, got %v", err)
	}
}

func TestReportsAddUp(t *testing.T) {
	s, ctx := newTestStore(t)
	user := testUser(t, s, ctx)
	a := testProduct(t, s, ctx, "a", 500, 200, 0, 50)
	b := testProduct(t, s, ctx, "b", 300, 100, 0, 50)

	for i := 0; i < 3; i++ {
		cart, _ := s.CurrentCart(ctx, user.ID)
		s.AddToCart(ctx, cart.ID, a.ID, 1, nil)
		s.AddToCart(ctx, cart.ID, b.ID, 2, nil)
		if _, err := s.Checkout(ctx, cart.ID, user.ID, 0, []Tender{{Method: "cash", Amount: 1100}}); err != nil {
			t.Fatalf("checkout %d: %v", i, err)
		}
	}

	board, err := s.Dashboard(ctx)
	if err != nil {
		t.Fatalf("dashboard: %v", err)
	}
	if board.Today.Count != 3 {
		t.Errorf("transaction count = %d, want 3", board.Today.Count)
	}
	if board.Today.Sales != 3300 {
		t.Errorf("sales = %s, want 33.00", board.Today.Sales)
	}
	// Cost is 3 x (2.00 + 2.00) = 12.00, so profit is 21.00.
	if board.Today.Profit != 2100 {
		t.Errorf("profit = %s, want 21.00", board.Today.Profit)
	}

	// The per-product breakdown must reconcile with the headline total.
	now := time.Now()
	dayStart := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	rows, err := s.SalesByProduct(ctx, dayStart, dayStart.AddDate(0, 0, 1), 10)
	if err != nil {
		t.Fatalf("sales by product: %v", err)
	}
	var revenue money.Amount
	for _, r := range rows {
		revenue += r.Revenue
	}
	if revenue != board.Today.Sales {
		t.Errorf("product rows total %s but the day says %s", revenue, board.Today.Sales)
	}
}
