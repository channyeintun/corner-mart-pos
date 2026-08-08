package store

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/channyeintun/pos/internal/models"
	"github.com/channyeintun/pos/internal/money"
)

// sellUnits rings up and pays for a quantity, back-dating the sale so it lands
// inside the replenishment lookback window.
func sellUnits(t *testing.T, s *Store, ctx context.Context, userID, productID int64, qty float64, daysAgo int) {
	t.Helper()
	cart, err := s.CurrentCart(ctx, userID)
	if err != nil {
		t.Fatalf("cart: %v", err)
	}
	if err := s.AddToCart(ctx, cart.ID, productID, qty, nil); err != nil {
		t.Fatalf("add to cart: %v", err)
	}
	if _, err := s.Checkout(ctx, cart.ID, userID, 0, []Tender{{Method: "cash", Amount: 100000}}); err != nil {
		t.Fatalf("checkout: %v", err)
	}
	if daysAgo > 0 {
		when := formatTime(time.Now().AddDate(0, 0, -daysAgo))
		if _, err := s.db.ExecContext(ctx, `UPDATE sales SET created_at = ? WHERE id = ?`, when, cart.ID); err != nil {
			t.Fatalf("back-date sale: %v", err)
		}
	}
}

func rowFor(plan ReplenishPlan, productID int64) (ReplenishRow, bool) {
	for _, r := range plan.Rows {
		if r.Product.ID == productID {
			return r, true
		}
	}
	return ReplenishRow{}, false
}

// The worksheet's whole job: flag what is running out, and say how much to buy.
func TestReplenishmentSuggestsFromSalesVelocity(t *testing.T) {
	s, ctx := newTestStore(t)
	user := testUser(t, s, ctx)

	// 30 sold over the 30-day window is 1 a day. With a 3-day lead time and 14
	// days of cover the shelf should be taken to 17, and 6 are on hand.
	p := testProduct(t, s, ctx, "cola", 199, 80, 0, 36)
	for i := 1; i <= 6; i++ {
		sellUnits(t, s, ctx, user.ID, p.ID, 5, i*4)
	}
	p, _ = s.Product(ctx, p.ID)
	p.ReorderLevel = 10
	if _, err := s.SaveProduct(ctx, p); err != nil {
		t.Fatalf("set reorder level: %v", err)
	}

	plan, err := s.Replenishment(ctx, ReplenishFilter{})
	if err != nil {
		t.Fatalf("replenishment: %v", err)
	}
	row, ok := rowFor(plan, p.ID)
	if !ok {
		t.Fatalf("cola is not on the worksheet: %+v", plan.Rows)
	}

	if row.SoldQty != 30 {
		t.Errorf("sold = %g, want 30 over the window", row.SoldQty)
	}
	if row.DailyRate != 1 {
		t.Errorf("daily rate = %g, want 1 a day", row.DailyRate)
	}
	if row.OnHand != 6 {
		t.Fatalf("on hand = %g, want 6", row.OnHand)
	}
	if row.DaysOfCover != 6 {
		t.Errorf("cover = %g days, want 6", row.DaysOfCover)
	}
	// target 17, less 6 on hand.
	if row.SuggestQty != 11 {
		t.Errorf("suggested = %g, want 11", row.SuggestQty)
	}
	if row.Reason != ReasonBelowLevel {
		t.Errorf("reason = %q, want %q", row.Reason, ReasonBelowLevel)
	}
	if row.LineCost != 880 {
		t.Errorf("line cost = %s, want 8.80", row.LineCost)
	}
}

// A fast seller can be above its reorder level — or have none set at all — and
// still be gone before anything ordered today could arrive.
func TestReplenishmentFlagsWhatRunsOutBeforeDeliveryLands(t *testing.T) {
	s, ctx := newTestStore(t)
	user := testUser(t, s, ctx)

	p := testProduct(t, s, ctx, "rolls", 120, 50, 0, 62)
	p.ReorderLevel = 0 // the owner never set one
	if _, err := s.SaveProduct(ctx, p); err != nil {
		t.Fatalf("clear reorder level: %v", err)
	}
	// 60 over 30 days is 2 a day, and 2 are left: one day of cover against a
	// three-day lead time.
	for i := 1; i <= 6; i++ {
		sellUnits(t, s, ctx, user.ID, p.ID, 10, i*4)
	}

	plan, err := s.Replenishment(ctx, ReplenishFilter{})
	if err != nil {
		t.Fatalf("replenishment: %v", err)
	}
	row, ok := rowFor(plan, p.ID)
	if !ok {
		t.Fatalf("a fast seller down to one day of cover was not flagged: %+v", plan.Rows)
	}
	if row.Reason != ReasonRunsOut {
		t.Errorf("reason = %q, want %q", row.Reason, ReasonRunsOut)
	}
	if row.DailyRate != 2 || row.DaysOfCover != 1 {
		t.Errorf("rate %g cover %g days, want 2 a day and 1 day", row.DailyRate, row.DaysOfCover)
	}
	// Target 2 × (3 + 14) = 34, less the 2 on hand.
	if row.SuggestQty != 32 {
		t.Errorf("suggested = %g, want 32", row.SuggestQty)
	}
}

// Something nobody buys should not be reordered just because its shelf looks
// thin — but an empty shelf still gets flagged, because a gap sells nothing.
func TestReplenishmentIgnoresProductsThatDoNotSell(t *testing.T) {
	s, ctx := newTestStore(t)

	slow := testProduct(t, s, ctx, "slow", 500, 200, 0, 40)
	empty := testProduct(t, s, ctx, "empty", 500, 200, 0, 0)

	plan, err := s.Replenishment(ctx, ReplenishFilter{})
	if err != nil {
		t.Fatalf("replenishment: %v", err)
	}
	if _, ok := rowFor(plan, slow.ID); ok {
		t.Error("a well-stocked product with no sales was flagged for reorder")
	}
	row, ok := rowFor(plan, empty.ID)
	if !ok {
		t.Fatal("an empty shelf was not flagged")
	}
	if row.Reason != ReasonOutOfStock {
		t.Errorf("reason = %q, want %q", row.Reason, ReasonOutOfStock)
	}
	if !row.NeverSold() || row.DaysOfCover != -1 {
		t.Errorf("a product with no sales should report no rate: %+v", row)
	}

	// Asking for everything shows it anyway, with nothing to order.
	all, err := s.Replenishment(ctx, ReplenishFilter{IncludeAll: true})
	if err != nil {
		t.Fatalf("replenishment (all): %v", err)
	}
	row, ok = rowFor(all, slow.ID)
	if !ok {
		t.Fatal("'show everything' left out a healthy product")
	}
	if row.Reason != "" || row.SuggestQty != 0 {
		t.Errorf("a healthy product should suggest nothing: %+v", row)
	}
}

// The one thing the worksheet must never do is order the same case twice
// because last week's delivery has not turned up yet.
func TestReplenishmentSubtractsWhatIsAlreadyOnOrder(t *testing.T) {
	s, ctx := newTestStore(t)
	user := testUser(t, s, ctx)
	p := testProduct(t, s, ctx, "beans", 199, 80, 0, 2)

	before, err := s.Replenishment(ctx, ReplenishFilter{})
	if err != nil {
		t.Fatalf("replenishment: %v", err)
	}
	first, ok := rowFor(before, p.ID)
	if !ok {
		t.Fatal("a low product was not flagged")
	}

	supplierID, err := s.SaveSupplier(ctx, models.Supplier{Name: "Metro", IsActive: true})
	if err != nil {
		t.Fatalf("supplier: %v", err)
	}
	if _, err := s.CreatePurchaseOrder(ctx, supplierID, user.ID, nil, "",
		[]POLine{{ProductID: p.ID, Qty: 20, UnitCost: 80}}); err != nil {
		t.Fatalf("create po: %v", err)
	}

	after, err := s.Replenishment(ctx, ReplenishFilter{})
	if err != nil {
		t.Fatalf("replenishment: %v", err)
	}
	if row, ok := rowFor(after, p.ID); ok {
		t.Errorf("still asking to buy %g of something with 20 on order: %+v", row.SuggestQty, row)
	}
	_ = first

	// And once the delivery is closed short, those units stop counting.
	po, err := s.PurchaseOrders(ctx, "open", 10)
	if err != nil || len(po) != 1 {
		t.Fatalf("open orders: %v %d", err, len(po))
	}
	full, _ := s.PurchaseOrder(ctx, po[0].ID)
	if err := s.ReceivePurchaseOrder(ctx, full.ID, user.ID,
		[]ReceiveLine{{ItemID: full.Items[0].ID, Qty: 1, UnitCost: 80}}); err != nil {
		t.Fatalf("receive one: %v", err)
	}
	if err := s.ClosePurchaseOrder(ctx, full.ID); err != nil {
		t.Fatalf("close short: %v", err)
	}
	closed, err := s.Replenishment(ctx, ReplenishFilter{})
	if err != nil {
		t.Fatalf("replenishment: %v", err)
	}
	if _, ok := rowFor(closed, p.ID); !ok {
		t.Error("closing an order short did not release its undelivered units")
	}
}

// An empty shelf is always worth showing the owner. It is not always worth
// ordering again — if a delivery is already on its way, ordering more is how a
// stockroom ends up with six months of crisps.
func TestOutOfStockWithADeliveryComingSuggestsNothing(t *testing.T) {
	s, ctx := newTestStore(t)
	user := testUser(t, s, ctx)
	p := testProduct(t, s, ctx, "cola", 199, 80, 0, 0)

	plan, err := s.Replenishment(ctx, ReplenishFilter{})
	if err != nil {
		t.Fatalf("replenishment: %v", err)
	}
	row, ok := rowFor(plan, p.ID)
	if !ok || row.SuggestQty <= 0 {
		t.Fatalf("an empty shelf with nothing coming should suggest an order: %+v", row)
	}

	supplierID, _ := s.SaveSupplier(ctx, models.Supplier{Name: "Metro", IsActive: true})
	if _, err := s.CreatePurchaseOrder(ctx, supplierID, user.ID, nil, "",
		[]POLine{{ProductID: p.ID, Qty: 48, UnitCost: 80}}); err != nil {
		t.Fatalf("create po: %v", err)
	}

	plan, err = s.Replenishment(ctx, ReplenishFilter{})
	if err != nil {
		t.Fatalf("replenishment: %v", err)
	}
	row, ok = rowFor(plan, p.ID)
	if !ok {
		t.Fatal("an empty shelf dropped off the worksheet entirely")
	}
	if row.Reason != ReasonOutOfStock {
		t.Errorf("reason = %q, want the empty shelf still called out", row.Reason)
	}
	if row.SuggestQty != 0 || row.LineCost != 0 {
		t.Errorf("suggested %g costing %s, want nothing — 48 are already coming",
			row.SuggestQty, row.LineCost)
	}
	if row.OnOrder != 48 {
		t.Errorf("on order = %g, want 48", row.OnOrder)
	}
}

// Cases come in packs; an order for eleven of a pack of twelve is not an order
// any wholesaler will accept.
func TestSuggestionsRoundUpToWholePacks(t *testing.T) {
	s, ctx := newTestStore(t)

	id, err := s.SaveProduct(ctx, models.Product{
		SKU: "SKU-PACK", Name: "crisps", Price: 100, Cost: 40, Unit: "ea",
		TrackStock: true, IsActive: true, ReorderLevel: 10, ReorderQty: 12,
	})
	if err != nil {
		t.Fatalf("save product: %v", err)
	}
	if err := s.AdjustStock(ctx, StockChange{
		ProductID: id, Kind: models.MoveReceive, QtyDelta: 4, UnitCost: 40,
	}); err != nil {
		t.Fatalf("stock: %v", err)
	}

	plan, err := s.Replenishment(ctx, ReplenishFilter{})
	if err != nil {
		t.Fatalf("replenishment: %v", err)
	}
	row, ok := rowFor(plan, id)
	if !ok {
		t.Fatal("a low product was not flagged")
	}
	// Needs 6 to reach the level of 10; a pack is 12, so it buys a pack.
	if row.SuggestQty != 12 {
		t.Errorf("suggested = %g, want a whole pack of 12", row.SuggestQty)
	}
}

// The owner ticks what is low; who sells it is the shop's problem, not theirs.
func TestOrdersAreGroupedBySupplier(t *testing.T) {
	s, ctx := newTestStore(t)
	user := testUser(t, s, ctx)

	metro, err := s.SaveSupplier(ctx, models.Supplier{Name: "Metro", IsActive: true})
	if err != nil {
		t.Fatalf("supplier: %v", err)
	}
	dairy, err := s.SaveSupplier(ctx, models.Supplier{Name: "Dairy Co", IsActive: true})
	if err != nil {
		t.Fatalf("supplier: %v", err)
	}

	cola := testProduct(t, s, ctx, "cola", 199, 80, 0, 1)
	chips := testProduct(t, s, ctx, "chips", 149, 60, 0, 1)
	milk := testProduct(t, s, ctx, "milk", 249, 120, 0, 1)
	for id, supplier := range map[int64]int64{cola.ID: metro, chips.ID: metro, milk.ID: dairy} {
		p, _ := s.Product(ctx, id)
		p.SupplierID = supplier
		if _, err := s.SaveProduct(ctx, p); err != nil {
			t.Fatalf("assign supplier: %v", err)
		}
	}

	orders, err := s.CreatePurchaseOrdersBySupplier(ctx, user.ID, nil, "weekly run", []POLine{
		{ProductID: cola.ID, Qty: 24, UnitCost: 80},
		{ProductID: milk.ID, Qty: 12, UnitCost: 120},
		{ProductID: chips.ID, Qty: 10, UnitCost: 60},
	})
	if err != nil {
		t.Fatalf("grouped orders: %v", err)
	}
	if len(orders) != 2 {
		t.Fatalf("expected one order per supplier, got %d", len(orders))
	}

	byName := map[string]models.PurchaseOrder{}
	for _, po := range orders {
		byName[po.SupplierName] = po
	}
	if got := byName["Metro"]; len(got.Items) != 2 || got.Total != 2520 {
		t.Errorf("Metro order has %d lines totalling %s, want 2 lines and 25.20", len(got.Items), got.Total)
	}
	if got := byName["Dairy Co"]; len(got.Items) != 1 || got.Total != 1440 {
		t.Errorf("Dairy order has %d lines totalling %s, want 1 line and 14.40", len(got.Items), got.Total)
	}
	if orders[0].PONo == orders[1].PONo {
		t.Error("both orders were given the same document number")
	}
}

// A product nobody supplies cannot be ordered, and the whole batch is refused
// rather than half-raised: the owner must not believe they have ordered
// something they have not.
func TestGroupedOrdersRefuseProductsWithNoSupplier(t *testing.T) {
	s, ctx := newTestStore(t)
	user := testUser(t, s, ctx)

	metro, _ := s.SaveSupplier(ctx, models.Supplier{Name: "Metro", IsActive: true})
	cola := testProduct(t, s, ctx, "cola", 199, 80, 0, 1)
	orphan := testProduct(t, s, ctx, "orphan", 199, 80, 0, 1)
	withSupplier, _ := s.Product(ctx, cola.ID)
	withSupplier.SupplierID = metro
	if _, err := s.SaveProduct(ctx, withSupplier); err != nil {
		t.Fatalf("assign supplier: %v", err)
	}

	_, err := s.CreatePurchaseOrdersBySupplier(ctx, user.ID, nil, "", []POLine{
		{ProductID: cola.ID, Qty: 6, UnitCost: 80},
		{ProductID: orphan.ID, Qty: 6, UnitCost: 80},
	})
	if !errors.Is(err, ErrConflict) {
		t.Fatalf("a supplierless product should be refused, got %v", err)
	}
	orders, err := s.PurchaseOrders(ctx, "", 10)
	if err != nil {
		t.Fatalf("list orders: %v", err)
	}
	if len(orders) != 0 {
		t.Errorf("a rejected batch left %d orders behind", len(orders))
	}
}

// Receiving in two goes must land the same stock, the same ledger, and the
// same payables as receiving in one.
func TestPartialReceivingKeepsTheOrderOpen(t *testing.T) {
	s, ctx := newTestStore(t)
	user := testUser(t, s, ctx)
	p := testProduct(t, s, ctx, "chips", 149, 38, 0, 4)

	supplierID, _ := s.SaveSupplier(ctx, models.Supplier{Name: "Metro", IsActive: true})
	po, err := s.CreatePurchaseOrder(ctx, supplierID, user.ID, nil, "",
		[]POLine{{ProductID: p.ID, Qty: 24, UnitCost: 40}})
	if err != nil {
		t.Fatalf("create po: %v", err)
	}

	if err := s.ReceivePurchaseOrder(ctx, po.ID, user.ID,
		[]ReceiveLine{{ItemID: po.Items[0].ID, Qty: 10, UnitCost: 42}}); err != nil {
		t.Fatalf("receive: %v", err)
	}
	po, _ = s.PurchaseOrder(ctx, po.ID)
	if po.Status != "partial" || po.Outstanding() != 14 {
		t.Errorf("status %q with %g outstanding, want partial and 14", po.Status, po.Outstanding())
	}
	if po.ReceivedValue() != 420 {
		t.Errorf("received value = %s, want 4.20", po.ReceivedValue())
	}

	// The delivery is readable from the stock ledger, not kept twice.
	deliveries, err := s.PurchaseOrderDeliveries(ctx, po.ID)
	if err != nil {
		t.Fatalf("deliveries: %v", err)
	}
	if len(deliveries) != 1 || deliveries[0].QtyDelta != 10 || deliveries[0].UnitCost != 42 {
		t.Errorf("ledger does not describe the delivery: %+v", deliveries)
	}

	// A second delivery closes it.
	if err := s.ReceivePurchaseOrder(ctx, po.ID, user.ID,
		[]ReceiveLine{{ItemID: po.Items[0].ID, Qty: 14, UnitCost: 42}}); err != nil {
		t.Fatalf("receive rest: %v", err)
	}
	po, _ = s.PurchaseOrder(ctx, po.ID)
	if po.Status != "received" || po.Outstanding() != 0 {
		t.Errorf("status %q with %g outstanding, want received and 0", po.Status, po.Outstanding())
	}
	after, _ := s.Product(ctx, p.ID)
	if after.StockQty != 28 {
		t.Errorf("stock = %g, want 28", after.StockQty)
	}
	if deliveries, _ := s.PurchaseOrderDeliveries(ctx, po.ID); len(deliveries) != 2 {
		t.Errorf("expected two deliveries in the ledger, got %d", len(deliveries))
	}
}

func TestClosingShortKeepsWhatArrived(t *testing.T) {
	s, ctx := newTestStore(t)
	user := testUser(t, s, ctx)
	p := testProduct(t, s, ctx, "chips", 149, 38, 0, 0)

	supplierID, _ := s.SaveSupplier(ctx, models.Supplier{Name: "Metro", IsActive: true})
	po, _ := s.CreatePurchaseOrder(ctx, supplierID, user.ID, nil, "",
		[]POLine{{ProductID: p.ID, Qty: 24, UnitCost: 50}})

	// Nothing has arrived yet, so there is nothing to close short.
	if err := s.ClosePurchaseOrder(ctx, po.ID); !errors.Is(err, ErrConflict) {
		t.Fatalf("closing an undelivered order should be refused, got %v", err)
	}

	if err := s.ReceivePurchaseOrder(ctx, po.ID, user.ID,
		[]ReceiveLine{{ItemID: po.Items[0].ID, Qty: 18, UnitCost: 50}}); err != nil {
		t.Fatalf("receive: %v", err)
	}
	if err := s.ClosePurchaseOrder(ctx, po.ID); err != nil {
		t.Fatalf("close short: %v", err)
	}

	po, _ = s.PurchaseOrder(ctx, po.ID)
	if po.Status != "received" || po.IsOpen() {
		t.Errorf("status = %q, want a closed order", po.Status)
	}
	if po.Outstanding() != 0 {
		t.Errorf("%g units still outstanding on a closed order", po.Outstanding())
	}
	if po.Total != 900 {
		t.Errorf("order value = %s, want 9.00 — what actually arrived", po.Total)
	}
	after, _ := s.Product(ctx, p.ID)
	if after.StockQty != 18 {
		t.Errorf("stock = %g, want the 18 that arrived", after.StockQty)
	}
	if err := s.ReceivePurchaseOrder(ctx, po.ID, user.ID,
		[]ReceiveLine{{ItemID: po.Items[0].ID, Qty: 1}}); !errors.Is(err, ErrConflict) {
		t.Errorf("a closed order should refuse further deliveries, got %v", err)
	}
}

func TestPurchasingStatusAgreesWithTheWorksheet(t *testing.T) {
	s, ctx := newTestStore(t)
	user := testUser(t, s, ctx)
	p := testProduct(t, s, ctx, "cola", 199, 80, 0, 0)
	supplierID, _ := s.SaveSupplier(ctx, models.Supplier{Name: "Metro", IsActive: true})

	yesterday := time.Now().AddDate(0, 0, -1)
	if _, err := s.CreatePurchaseOrder(ctx, supplierID, user.ID, &yesterday, "",
		[]POLine{{ProductID: p.ID, Qty: 24, UnitCost: 80}}); err != nil {
		t.Fatalf("create po: %v", err)
	}

	st, err := s.PurchasingStatus(ctx)
	if err != nil {
		t.Fatalf("status: %v", err)
	}
	if st.OpenOrders != 1 || st.OpenValue != money.Amount(1920) {
		t.Errorf("open = %d worth %s, want 1 worth 19.20", st.OpenOrders, st.OpenValue)
	}
	if st.AwaitingUnits != 24 || st.AwaitingLines != 1 {
		t.Errorf("awaiting %g units on %d lines, want 24 on 1", st.AwaitingUnits, st.AwaitingLines)
	}
	if st.Overdue != 1 {
		t.Errorf("overdue = %d, want 1", st.Overdue)
	}
	if st.OutOfStock != 1 {
		t.Errorf("out of stock = %d, want 1", st.OutOfStock)
	}

	plan, err := s.Replenishment(ctx, ReplenishFilter{})
	if err != nil {
		t.Fatalf("replenishment: %v", err)
	}
	if st.NeedsReorder != len(plan.Rows) {
		t.Errorf("headline says %d need reordering but the worksheet lists %d",
			st.NeedsReorder, len(plan.Rows))
	}
}
