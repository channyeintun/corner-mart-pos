package store

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/channyeintun/pos/internal/models"
	"github.com/channyeintun/pos/internal/money"
	"github.com/channyeintun/pos/internal/pricing"
)

func day(offset int) *time.Time {
	t := time.Now().AddDate(0, 0, offset)
	return &t
}

func savePromo(t *testing.T, s *Store, ctx context.Context, p models.Promotion) int64 {
	t.Helper()
	if p.Name == "" {
		p.Name = "Offer"
	}
	p.IsActive = true
	id, err := s.SavePromotion(ctx, p)
	if err != nil {
		t.Fatalf("save promotion: %v", err)
	}
	return id
}

func lineOf(t *testing.T, s *Store, ctx context.Context, cartID int64) models.SaleItem {
	t.Helper()
	cart, err := s.Sale(ctx, cartID)
	if err != nil {
		t.Fatalf("reload cart: %v", err)
	}
	if len(cart.Items) != 1 {
		t.Fatalf("expected one line, got %d", len(cart.Items))
	}
	return cart.Items[0]
}

func TestSalePriceIsChargedAtTheTill(t *testing.T) {
	s, ctx := newTestStore(t)
	user := testUser(t, s, ctx)
	cola := testProduct(t, s, ctx, "cola", 199, 80, 0, 50)

	savePromo(t, s, ctx, models.Promotion{Promotion: pricing.Promotion{
		Name: "Weekend cola", Kind: pricing.SalePrice, Scope: pricing.ScopeProduct,
		ProductID: cola.ID, Price: 149, StartsOn: day(-1), EndsOn: day(1),
	}})

	// The shelf price is untouched; only what is charged moves.
	fresh, _ := s.Product(ctx, cola.ID)
	if fresh.Price != 199 {
		t.Errorf("list price = %s, a promotion must not rewrite it", fresh.Price)
	}
	if fresh.SellPrice() != 149 || !fresh.IsPriceCut() {
		t.Errorf("sell price = %s, want 1.49 with a visible cut", fresh.SellPrice())
	}

	cart, _ := s.CurrentCart(ctx, user.ID)
	if err := s.AddToCart(ctx, cart.ID, cola.ID, 2, nil); err != nil {
		t.Fatalf("add: %v", err)
	}
	line := lineOf(t, s, ctx, cart.ID)

	if line.UnitPrice != 149 || line.ListPrice != 199 {
		t.Errorf("charged %s against a list of %s, want 1.49 against 1.99", line.UnitPrice, line.ListPrice)
	}
	if line.PromoLabel != "Weekend cola" {
		t.Errorf("label = %q, want the promotion's name", line.PromoLabel)
	}
	if line.Saving() != 100 {
		t.Errorf("saving = %s, want 1.00 on two units", line.Saving())
	}

	full, _ := s.Sale(ctx, cart.ID)
	if full.Total != 298 || full.Savings() != 100 {
		t.Errorf("basket total %s saving %s, want 2.98 and 1.00", full.Total, full.Savings())
	}
}

func TestCategoryPercentageAppliesToItsProductsOnly(t *testing.T) {
	s, ctx := newTestStore(t)
	user := testUser(t, s, ctx)

	drinks, err := s.SaveCategory(ctx, models.Category{Name: "Test drinks", IsActive: true})
	if err != nil {
		t.Fatalf("category: %v", err)
	}
	cola := testProduct(t, s, ctx, "cola", 200, 80, 0, 50)
	crisps := testProduct(t, s, ctx, "crisps", 200, 80, 0, 50)
	cola.CategoryID = drinks
	if _, err := s.SaveProduct(ctx, cola); err != nil {
		t.Fatalf("assign category: %v", err)
	}

	savePromo(t, s, ctx, models.Promotion{Promotion: pricing.Promotion{
		Name: "Ten off drinks", Kind: pricing.PercentOff, Scope: pricing.ScopeCategory,
		CategoryID: drinks, PercentBP: 1000,
	}})

	cart, _ := s.CurrentCart(ctx, user.ID)
	s.AddToCart(ctx, cart.ID, cola.ID, 3, nil)
	s.AddToCart(ctx, cart.ID, crisps.ID, 1, nil)

	full, _ := s.Sale(ctx, cart.ID)
	if len(full.Items) != 2 {
		t.Fatalf("expected two lines, got %d", len(full.Items))
	}
	for _, it := range full.Items {
		switch it.ProductID {
		case cola.ID:
			// A percentage keeps the unit price and takes money off the line.
			if it.UnitPrice != 200 || it.Discount != 60 {
				t.Errorf("cola: unit %s discount %s, want 2.00 and 0.60", it.UnitPrice, it.Discount)
			}
			if !it.IsPromoted() {
				t.Error("cola line is not marked as promoted")
			}
		case crisps.ID:
			if it.IsPromoted() || it.Discount != 0 {
				t.Errorf("crisps were touched by a drinks promotion: %+v", it)
			}
		}
	}
	if full.Savings() != 60 {
		t.Errorf("savings = %s, want 0.60", full.Savings())
	}
}

// "2 for 5.00" only exists once the line holds two, which is why scanning the
// same item twice has to merge rather than open a second row.
func TestMultibuyAppliesAsTheQuantityGrows(t *testing.T) {
	s, ctx := newTestStore(t)
	user := testUser(t, s, ctx)
	cola := testProduct(t, s, ctx, "cola", 300, 100, 0, 50)

	savePromo(t, s, ctx, models.Promotion{Promotion: pricing.Promotion{
		Name: "2 for 5", Kind: pricing.Bundle, Scope: pricing.ScopeProduct,
		ProductID: cola.ID, BundleQty: 2, BundlePrice: 500,
	}})

	cart, _ := s.CurrentCart(ctx, user.ID)
	if err := s.AddToCart(ctx, cart.ID, cola.ID, 1, nil); err != nil {
		t.Fatalf("add: %v", err)
	}
	if line := lineOf(t, s, ctx, cart.ID); line.IsPromoted() {
		t.Errorf("one unit should not trigger the multibuy: %+v", line)
	}

	// Scanning the second one merges into the same line and earns the offer.
	if err := s.AddToCart(ctx, cart.ID, cola.ID, 1, nil); err != nil {
		t.Fatalf("add again: %v", err)
	}
	line := lineOf(t, s, ctx, cart.ID)
	if line.Qty != 2 {
		t.Fatalf("re-scanning opened a second line instead of merging: qty %g", line.Qty)
	}
	if line.Discount != 100 || line.Total != 500 {
		t.Errorf("discount %s total %s, want 1.00 and 5.00", line.Discount, line.Total)
	}

	// Taking one back off loses it again — the price follows the quantity.
	if err := s.SetCartLineQty(ctx, cart.ID, line.ID, 1); err != nil {
		t.Fatalf("reduce: %v", err)
	}
	if line := lineOf(t, s, ctx, cart.ID); line.IsPromoted() || line.Total != 300 {
		t.Errorf("the multibuy survived dropping back to one: %+v", line)
	}
}

// Two offers can reach the same line. Exactly one of them prices it, and it is
// the one the customer would rather have.
func TestOnlyTheBestOfferAppliesToALine(t *testing.T) {
	s, ctx := newTestStore(t)
	user := testUser(t, s, ctx)

	drinks, _ := s.SaveCategory(ctx, models.Category{Name: "Test drinks", IsActive: true})
	cola := testProduct(t, s, ctx, "cola", 200, 80, 0, 50)
	cola.CategoryID = drinks
	s.SaveProduct(ctx, cola)

	savePromo(t, s, ctx, models.Promotion{Promotion: pricing.Promotion{
		Name: "Ten off drinks", Kind: pricing.PercentOff, Scope: pricing.ScopeCategory,
		CategoryID: drinks, PercentBP: 1000, // 0.20 off
	}})
	savePromo(t, s, ctx, models.Promotion{Promotion: pricing.Promotion{
		Name: "Cola 1.50", Kind: pricing.SalePrice, Scope: pricing.ScopeProduct,
		ProductID: cola.ID, Price: 150, // 0.50 off
	}})

	cart, _ := s.CurrentCart(ctx, user.ID)
	s.AddToCart(ctx, cart.ID, cola.ID, 1, nil)
	line := lineOf(t, s, ctx, cart.ID)

	if line.PromoLabel != "Cola 1.50" {
		t.Errorf("label = %q, want the cheaper offer", line.PromoLabel)
	}
	if line.Total != 150 {
		t.Errorf("total = %s, want 1.50 — the offers must not stack", line.Total)
	}
}

// The person at the counter is the final authority: a hand-typed price or
// discount replaces the promotion rather than piling on top of it.
func TestManualPricingReplacesThePromotion(t *testing.T) {
	s, ctx := newTestStore(t)
	user := testUser(t, s, ctx)
	cola := testProduct(t, s, ctx, "cola", 200, 80, 0, 50)
	savePromo(t, s, ctx, models.Promotion{Promotion: pricing.Promotion{
		Name: "Cola 1.50", Kind: pricing.SalePrice, Scope: pricing.ScopeProduct,
		ProductID: cola.ID, Price: 150,
	}})

	cart, _ := s.CurrentCart(ctx, user.ID)
	s.AddToCart(ctx, cart.ID, cola.ID, 2, nil)
	line := lineOf(t, s, ctx, cart.ID)
	if !line.IsPromoted() {
		t.Fatalf("the promotion did not apply to begin with: %+v", line)
	}

	if err := s.SetCartLinePrice(ctx, cart.ID, line.ID, 175); err != nil {
		t.Fatalf("override price: %v", err)
	}
	line = lineOf(t, s, ctx, cart.ID)
	if line.UnitPrice != 175 || line.IsPromoted() || !line.IsManuallyPriced() {
		t.Errorf("after an override: %+v, want 1.75 with no promotion", line)
	}
	if line.Saving() != 0 {
		t.Errorf("saving = %s, a hand-typed price is not a promotional saving", line.Saving())
	}

	// And it stays overridden when the quantity changes.
	if err := s.SetCartLineQty(ctx, cart.ID, line.ID, 4); err != nil {
		t.Fatalf("change qty: %v", err)
	}
	if line = lineOf(t, s, ctx, cart.ID); line.UnitPrice != 175 || line.IsPromoted() {
		t.Errorf("re-pricing overruled the cashier: %+v", line)
	}
}

// A manual discount takes over from the promotion too — and clearing it hands
// the line back to the rules rather than losing the offer for good.
func TestManualDiscountReplacesAndThenReleasesTheLine(t *testing.T) {
	s, ctx := newTestStore(t)
	user := testUser(t, s, ctx)
	cola := testProduct(t, s, ctx, "cola", 200, 80, 0, 50)
	savePromo(t, s, ctx, models.Promotion{Promotion: pricing.Promotion{
		Name: "Cola 1.50", Kind: pricing.SalePrice, Scope: pricing.ScopeProduct,
		ProductID: cola.ID, Price: 150,
	}})

	cart, _ := s.CurrentCart(ctx, user.ID)
	s.AddToCart(ctx, cart.ID, cola.ID, 1, nil)
	line := lineOf(t, s, ctx, cart.ID)

	if err := s.SetCartLineDiscount(ctx, cart.ID, line.ID, 25); err != nil {
		t.Fatalf("set discount: %v", err)
	}
	line = lineOf(t, s, ctx, cart.ID)
	// Measured against the shelf price, not the promoted one.
	if line.UnitPrice != 200 || line.Discount != 25 || line.IsPromoted() {
		t.Errorf("after a manual discount: %+v, want 2.00 less 0.25 and no promotion", line)
	}

	if err := s.SetCartLineDiscount(ctx, cart.ID, line.ID, 0); err != nil {
		t.Fatalf("clear discount: %v", err)
	}
	line = lineOf(t, s, ctx, cart.ID)
	if !line.IsPromoted() || line.UnitPrice != 150 {
		t.Errorf("clearing the discount did not hand the line back to the rules: %+v", line)
	}
}

// A promotion that is not running today must not price anything, however it
// stopped: paused, not started, or finished.
func TestPromotionsOutsideTheirWindowDoNotPrice(t *testing.T) {
	s, ctx := newTestStore(t)
	user := testUser(t, s, ctx)
	cola := testProduct(t, s, ctx, "cola", 200, 80, 0, 50)

	future := savePromo(t, s, ctx, models.Promotion{Promotion: pricing.Promotion{
		Name: "Next week", Kind: pricing.SalePrice, Scope: pricing.ScopeProduct,
		ProductID: cola.ID, Price: 150, StartsOn: day(3), EndsOn: day(10),
	}})
	past := savePromo(t, s, ctx, models.Promotion{Promotion: pricing.Promotion{
		Name: "Last week", Kind: pricing.SalePrice, Scope: pricing.ScopeProduct,
		ProductID: cola.ID, Price: 140, StartsOn: day(-10), EndsOn: day(-3),
	}})

	cart, _ := s.CurrentCart(ctx, user.ID)
	s.AddToCart(ctx, cart.ID, cola.ID, 1, nil)
	if line := lineOf(t, s, ctx, cart.ID); line.IsPromoted() {
		t.Errorf("an out-of-window promotion priced a line: %+v", line)
	}

	// Bring the scheduled one forward and it takes effect immediately.
	promo, _ := s.Promotion(ctx, future)
	promo.StartsOn, promo.EndsOn = day(-1), day(1)
	if _, err := s.SavePromotion(ctx, promo); err != nil {
		t.Fatalf("reschedule: %v", err)
	}
	line := lineOf(t, s, ctx, cart.ID)
	if err := s.SetCartLineQty(ctx, cart.ID, line.ID, 1); err != nil {
		t.Fatalf("touch line: %v", err)
	}
	if line = lineOf(t, s, ctx, cart.ID); line.UnitPrice != 150 {
		t.Errorf("unit price = %s, want the rescheduled 1.50", line.UnitPrice)
	}

	// Pausing it puts the shelf price straight back.
	if err := s.SetPromotionActive(ctx, future, false); err != nil {
		t.Fatalf("pause: %v", err)
	}
	if err := s.SetCartLineQty(ctx, cart.ID, line.ID, 1); err != nil {
		t.Fatalf("touch line: %v", err)
	}
	if line = lineOf(t, s, ctx, cart.ID); line.UnitPrice != 200 || line.IsPromoted() {
		t.Errorf("a paused promotion is still pricing: %+v", line)
	}

	if got, _ := s.Promotion(ctx, past); got.Status(time.Now()) != pricing.StatusEnded {
		t.Errorf("a finished promotion reports %q", got.Status(time.Now()))
	}
}

// The point of the whole snapshot design: what was charged stays charged.
func TestHistoryKeepsThePriceAfterThePromotionChanges(t *testing.T) {
	s, ctx := newTestStore(t)
	user := testUser(t, s, ctx)
	cola := testProduct(t, s, ctx, "cola", 200, 80, 0, 50)
	promoID := savePromo(t, s, ctx, models.Promotion{Promotion: pricing.Promotion{
		Name: "Cola 1.50", Kind: pricing.SalePrice, Scope: pricing.ScopeProduct,
		ProductID: cola.ID, Price: 150,
	}})

	cart, _ := s.CurrentCart(ctx, user.ID)
	s.AddToCart(ctx, cart.ID, cola.ID, 2, nil)
	result, err := s.Checkout(ctx, cart.ID, user.ID, 0, []Tender{{Method: "cash", Amount: 300}})
	if err != nil {
		t.Fatalf("checkout: %v", err)
	}
	if result.Sale.Total != 300 {
		t.Fatalf("total = %s, want 3.00", result.Sale.Total)
	}

	// Everything about the offer then changes, and the promotion is deleted.
	if err := s.DeletePromotion(ctx, promoID); err != nil {
		t.Fatalf("delete promotion: %v", err)
	}
	after, _ := s.Product(ctx, cola.ID)
	after.Price = 400
	if _, err := s.SaveProduct(ctx, after); err != nil {
		t.Fatalf("raise the shelf price: %v", err)
	}

	sale, err := s.Sale(ctx, result.Sale.ID)
	if err != nil {
		t.Fatalf("reload sale: %v", err)
	}
	line := sale.Items[0]
	if line.UnitPrice != 150 || line.ListPrice != 200 {
		t.Errorf("history moved: charged %s against a list of %s, want 1.50 against 2.00",
			line.UnitPrice, line.ListPrice)
	}
	if line.PromoLabel != "Cola 1.50" {
		t.Errorf("the receipt lost the promotion's name: %q", line.PromoLabel)
	}
	if sale.Total != 300 || sale.Savings() != 100 {
		t.Errorf("total %s savings %s, want 3.00 and 1.00", sale.Total, sale.Savings())
	}

	// And a refund gives back what was actually paid, not today's price.
	refund, err := s.RefundSale(ctx, sale.ID, user.ID, 0,
		[]RefundLine{{SaleItemID: line.ID, Qty: 1}}, "cash", "", true)
	if err != nil {
		t.Fatalf("refund: %v", err)
	}
	if refund.Total != 150 {
		t.Errorf("refund = %s, want the 1.50 the customer paid", refund.Total)
	}
}

// A basket left open across the end of an offer is charged at the price that is
// valid when it is paid for.
func TestCheckoutRepricesAgainstTodaysOffers(t *testing.T) {
	s, ctx := newTestStore(t)
	user := testUser(t, s, ctx)
	cola := testProduct(t, s, ctx, "cola", 200, 80, 0, 50)
	promoID := savePromo(t, s, ctx, models.Promotion{Promotion: pricing.Promotion{
		Name: "Cola 1.50", Kind: pricing.SalePrice, Scope: pricing.ScopeProduct,
		ProductID: cola.ID, Price: 150,
	}})

	cart, _ := s.CurrentCart(ctx, user.ID)
	s.AddToCart(ctx, cart.ID, cola.ID, 1, nil)
	if line := lineOf(t, s, ctx, cart.ID); line.UnitPrice != 150 {
		t.Fatalf("the promotion did not apply: %s", line.UnitPrice)
	}

	// The offer is pulled while the basket sits on the counter.
	if err := s.SetPromotionActive(ctx, promoID, false); err != nil {
		t.Fatalf("pause: %v", err)
	}
	result, err := s.Checkout(ctx, cart.ID, user.ID, 0, []Tender{{Method: "cash", Amount: 500}})
	if err != nil {
		t.Fatalf("checkout: %v", err)
	}
	if result.Sale.Total != 200 {
		t.Errorf("total = %s, want the 2.00 that was valid at the moment of sale", result.Sale.Total)
	}
	if result.Sale.Items[0].IsPromoted() {
		t.Error("a withdrawn promotion was still recorded against the sale")
	}
}

func TestPromotionValidationRefusesNonsense(t *testing.T) {
	s, ctx := newTestStore(t)
	cola := testProduct(t, s, ctx, "cola", 200, 80, 0, 10)

	cases := []struct {
		name  string
		promo models.Promotion
	}{
		{"no name", models.Promotion{Promotion: pricing.Promotion{
			Kind: pricing.SalePrice, Scope: pricing.ScopeProduct, ProductID: cola.ID, Price: 150}}},
		{"no product", models.Promotion{Promotion: pricing.Promotion{
			Name: "x", Kind: pricing.SalePrice, Scope: pricing.ScopeProduct, Price: 150}}},
		{"no price", models.Promotion{Promotion: pricing.Promotion{
			Name: "x", Kind: pricing.SalePrice, Scope: pricing.ScopeProduct, ProductID: cola.ID}}},
		{"percentage over 100", models.Promotion{Promotion: pricing.Promotion{
			Name: "x", Kind: pricing.PercentOff, Scope: pricing.ScopeProduct, ProductID: cola.ID, PercentBP: 12000}}},
		{"multibuy of one", models.Promotion{Promotion: pricing.Promotion{
			Name: "x", Kind: pricing.Bundle, Scope: pricing.ScopeProduct, ProductID: cola.ID,
			BundleQty: 1, BundlePrice: 100}}},
		{"ends before it starts", models.Promotion{Promotion: pricing.Promotion{
			Name: "x", Kind: pricing.SalePrice, Scope: pricing.ScopeProduct, ProductID: cola.ID,
			Price: 150, StartsOn: day(5), EndsOn: day(1)}}},
	}
	for _, c := range cases {
		if _, err := s.SavePromotion(ctx, c.promo); !errors.Is(err, ErrConflict) {
			t.Errorf("%s: expected a rejection, got %v", c.name, err)
		}
	}
}

func TestPromotionUsageReportsWhatWasGivenAway(t *testing.T) {
	s, ctx := newTestStore(t)
	user := testUser(t, s, ctx)
	cola := testProduct(t, s, ctx, "cola", 200, 80, 0, 50)
	promoID := savePromo(t, s, ctx, models.Promotion{Promotion: pricing.Promotion{
		Name: "Cola 1.50", Kind: pricing.SalePrice, Scope: pricing.ScopeProduct,
		ProductID: cola.ID, Price: 150,
	}})

	for i := 0; i < 3; i++ {
		cart, _ := s.CurrentCart(ctx, user.ID)
		s.AddToCart(ctx, cart.ID, cola.ID, 2, nil)
		if _, err := s.Checkout(ctx, cart.ID, user.ID, 0, []Tender{{Method: "cash", Amount: 300}}); err != nil {
			t.Fatalf("checkout %d: %v", i, err)
		}
	}

	now := time.Now()
	usage, err := s.PromotionUsage(ctx, now.AddDate(0, 0, -1), now.AddDate(0, 0, 1))
	if err != nil {
		t.Fatalf("usage: %v", err)
	}
	use := usage[promoID]
	if use.Lines != 3 || use.Qty != 6 {
		t.Errorf("used on %d lines for %g units, want 3 and 6", use.Lines, use.Qty)
	}
	if use.GivenAway != money.Amount(300) {
		t.Errorf("given away = %s, want 3.00", use.GivenAway)
	}
	if use.Revenue != 900 {
		t.Errorf("revenue = %s, want 9.00", use.Revenue)
	}
}
