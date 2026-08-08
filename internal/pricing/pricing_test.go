package pricing

import (
	"testing"
	"time"

	"github.com/channyeintun/pos/internal/money"
)

const (
	cola     = int64(1)
	crisps   = int64(2)
	drinks   = int64(10)
	noCat    = int64(0)
	anyOther = int64(99)
)

func date(s string) time.Time {
	t, err := time.Parse("2006-01-02", s)
	if err != nil {
		panic(err)
	}
	return t
}

func ptr(t time.Time) *time.Time { return &t }

func salePrice(id int64, productID int64, price money.Amount) Promotion {
	return Promotion{ID: id, Name: "Sale", Kind: SalePrice, Scope: ScopeProduct,
		ProductID: productID, Price: price, IsActive: true}
}

func percentOff(id, categoryID int64, bp int64) Promotion {
	return Promotion{ID: id, Name: "Percent", Kind: PercentOff, Scope: ScopeCategory,
		CategoryID: categoryID, PercentBP: bp, IsActive: true}
}

func bundle(id, productID int64, qty float64, price money.Amount) Promotion {
	return Promotion{ID: id, Name: "Multibuy", Kind: Bundle, Scope: ScopeProduct,
		ProductID: productID, BundleQty: qty, BundlePrice: price, IsActive: true}
}

func TestNoPromotionsLeavesTheShelfPrice(t *testing.T) {
	q := Apply(199, 3, cola, drinks, date("2026-06-01"), nil)
	if q.IsPromoted() {
		t.Fatalf("nothing should have applied: %+v", q)
	}
	if q.UnitPrice != 199 || q.ListPrice != 199 || q.Discount != 0 {
		t.Errorf("got %+v, want the list price untouched", q)
	}
	if q.Total(3) != 597 {
		t.Errorf("total = %s, want 5.97", q.Total(3))
	}
}

func TestSalePriceReplacesTheUnitPrice(t *testing.T) {
	promos := []Promotion{salePrice(1, cola, 149)}
	q := Apply(199, 2, cola, drinks, date("2026-06-01"), promos)

	if q.UnitPrice != 149 {
		t.Errorf("unit price = %s, want 1.49", q.UnitPrice)
	}
	if q.ListPrice != 199 {
		t.Errorf("list price = %s, want the shelf price 1.99 kept", q.ListPrice)
	}
	if q.Discount != 0 {
		t.Errorf("a sale price should move the unit price, not discount the line: %s", q.Discount)
	}
	if q.Total(2) != 298 || q.Saving(2) != 100 {
		t.Errorf("total %s saving %s, want 2.98 and 1.00", q.Total(2), q.Saving(2))
	}
}

// A sale price that is no longer below the shelf price is a price rise wearing
// a promotion's clothes. It must be ignored, not applied.
func TestSalePriceAboveShelfPriceIsIgnored(t *testing.T) {
	promos := []Promotion{salePrice(1, cola, 250)}
	if q := Apply(199, 1, cola, drinks, date("2026-06-01"), promos); q.IsPromoted() {
		t.Errorf("a dearer sale price applied: %+v", q)
	}
}

func TestPercentOffAppliesToAWholeCategory(t *testing.T) {
	promos := []Promotion{percentOff(1, drinks, 1500)}
	q := Apply(199, 2, cola, drinks, date("2026-06-01"), promos)

	if q.UnitPrice != 199 {
		t.Errorf("unit price = %s, want the shelf price kept", q.UnitPrice)
	}
	// 15% of 3.98 = 0.597, rounded half away from zero.
	if q.Discount != 60 {
		t.Errorf("discount = %s, want 0.60", q.Discount)
	}
	if q.Total(2) != 338 {
		t.Errorf("total = %s, want 3.38", q.Total(2))
	}

	// A product in another category is untouched by it.
	if other := Apply(199, 2, crisps, anyOther, date("2026-06-01"), promos); other.IsPromoted() {
		t.Errorf("a category promotion reached outside its category: %+v", other)
	}
}

func TestBundlePricesWholeGroupsAndLeavesTheRemainderAlone(t *testing.T) {
	promos := []Promotion{bundle(1, cola, 2, 500)}
	on := date("2026-06-01")

	// One on its own is not a bundle yet.
	if q := Apply(300, 1, cola, drinks, on, promos); q.IsPromoted() {
		t.Errorf("a single unit should not trigger 2 for 5.00: %+v", q)
	}

	// Two make one bundle: 6.00 becomes 5.00.
	q := Apply(300, 2, cola, drinks, on, promos)
	if q.Total(2) != 500 || q.Discount != 100 {
		t.Errorf("total %s discount %s, want 5.00 and 1.00", q.Total(2), q.Discount)
	}

	// Five make two bundles and a single: 5.00 + 5.00 + 3.00.
	q = Apply(300, 5, cola, drinks, on, promos)
	if q.Total(5) != 1300 {
		t.Errorf("total = %s, want 13.00", q.Total(5))
	}
	if q.Saving(5) != 200 {
		t.Errorf("saving = %s, want 2.00", q.Saving(5))
	}
}

// A bundle that costs more than buying them loose is not an offer.
func TestBundleDearerThanTheShelfIsIgnored(t *testing.T) {
	promos := []Promotion{bundle(1, cola, 2, 700)}
	if q := Apply(300, 2, cola, drinks, date("2026-06-01"), promos); q.IsPromoted() {
		t.Errorf("a dearer bundle applied: %+v", q)
	}
}

func TestScheduleWindowIsInclusiveOnBothDays(t *testing.T) {
	p := salePrice(1, cola, 149)
	p.StartsOn = ptr(date("2026-06-01"))
	p.EndsOn = ptr(date("2026-06-03"))
	promos := []Promotion{p}

	for _, tc := range []struct {
		on   string
		want bool
	}{
		{"2026-05-31", false},
		{"2026-06-01", true}, // the first day counts
		{"2026-06-02", true},
		{"2026-06-03", true}, // and so does the last
		{"2026-06-04", false},
	} {
		got := Apply(199, 1, cola, drinks, date(tc.on), promos).IsPromoted()
		if got != tc.want {
			t.Errorf("on %s applied=%v, want %v", tc.on, got, tc.want)
		}
	}

	// Time of day on the closing date does not end it early.
	end := time.Date(2026, 6, 3, 23, 55, 0, 0, time.Local)
	if !Apply(199, 1, cola, drinks, end, promos).IsPromoted() {
		t.Error("the promotion stopped before the end of its last day")
	}
}

func TestPausedPromotionsDoNotPrice(t *testing.T) {
	p := salePrice(1, cola, 149)
	p.IsActive = false
	if q := Apply(199, 1, cola, drinks, date("2026-06-01"), []Promotion{p}); q.IsPromoted() {
		t.Errorf("a switched-off promotion priced a line: %+v", q)
	}
}

// The headline rule: when several offers could apply, the customer gets the
// cheapest one, and only one.
func TestCheapestOfferWinsAndNeverStacks(t *testing.T) {
	promos := []Promotion{
		percentOff(1, drinks, 1000), // 10% off 1.99 = 0.20 off
		salePrice(2, cola, 149),     // 0.50 off
		bundle(3, cola, 3, 500),     // irrelevant at qty 1
	}
	q := Apply(199, 1, cola, drinks, date("2026-06-01"), promos)

	if q.PromotionID != 2 {
		t.Errorf("promotion %d won, want the 1.49 sale price (2)", q.PromotionID)
	}
	if q.Total(1) != 149 {
		t.Errorf("total = %s, want 1.49 — the offers must not stack", q.Total(1))
	}
}

// The same set of offers can produce a different winner at a different
// quantity, which is exactly what "cheapest for the customer" means.
func TestTheWinnerCanChangeWithQuantity(t *testing.T) {
	promos := []Promotion{
		salePrice(1, cola, 180),
		bundle(2, cola, 3, 450),
	}
	on := date("2026-06-01")

	if q := Apply(200, 1, cola, drinks, on, promos); q.PromotionID != 1 {
		t.Errorf("at qty 1 promotion %d won, want the sale price", q.PromotionID)
	}
	// Three at 1.80 is 5.40; three for 4.50 is better.
	if q := Apply(200, 3, cola, drinks, on, promos); q.PromotionID != 2 || q.Total(3) != 450 {
		t.Errorf("at qty 3 got promotion %d total %s, want the bundle at 4.50", q.PromotionID, q.Total(3))
	}
}

func TestTieBreaksAreDeterministic(t *testing.T) {
	on := date("2026-06-01")

	// Same saving, different scope: the one aimed at the product wins.
	specific := salePrice(1, cola, 150)
	broad := Promotion{ID: 2, Kind: SalePrice, Scope: ScopeCategory, CategoryID: drinks,
		Price: 150, IsActive: true}
	if q := Apply(200, 1, cola, drinks, on, []Promotion{broad, specific}); q.PromotionID != 1 {
		t.Errorf("promotion %d won, want the product-scoped one", q.PromotionID)
	}

	// Same saving and scope: priority decides.
	low := salePrice(3, cola, 150)
	high := salePrice(4, cola, 150)
	high.Priority = 5
	if q := Apply(200, 1, cola, drinks, on, []Promotion{high, low}); q.PromotionID != 4 {
		t.Errorf("promotion %d won, want the higher priority one", q.PromotionID)
	}

	// Same saving, scope and priority: the newer one wins, whatever order the
	// caller happened to hand them over in.
	older, newer := salePrice(7, cola, 150), salePrice(9, cola, 150)
	for _, order := range [][]Promotion{{older, newer}, {newer, older}} {
		if q := Apply(200, 1, cola, drinks, on, order); q.PromotionID != 9 {
			t.Errorf("promotion %d won, want the newer one (9)", q.PromotionID)
		}
	}
}

func TestShelfAdvertisesAMultibuyEvenThoughOneCostsTheSame(t *testing.T) {
	promos := []Promotion{bundle(1, cola, 2, 500)}
	q, p, ok := Shelf(300, cola, drinks, date("2026-06-01"), promos)

	if q.UnitPrice != 300 {
		t.Errorf("unit price = %s, want the shelf price for a single", q.UnitPrice)
	}
	if !ok || p.ID != 1 {
		t.Fatalf("the multibuy should still be advertised, got ok=%v %+v", ok, p)
	}
	if q.Label != "Multibuy" {
		t.Errorf("label = %q, want the promotion's name", q.Label)
	}
}

func TestShelfShowsACutPrice(t *testing.T) {
	promos := []Promotion{salePrice(1, cola, 149)}
	q, p, ok := Shelf(199, cola, drinks, date("2026-06-01"), promos)
	if !ok || p.ID != 1 || q.UnitPrice != 149 || q.ListPrice != 199 {
		t.Errorf("got ok=%v promo=%d unit=%s list=%s, want the 1.49 sale price",
			ok, p.ID, q.UnitPrice, q.ListPrice)
	}
}

func TestStatusReadsTheWindow(t *testing.T) {
	now := date("2026-06-10")
	cases := []struct {
		name  string
		promo Promotion
		want  string
	}{
		{"open ended", salePrice(1, cola, 149), StatusRunning},
		{"switched off", Promotion{Kind: SalePrice, Scope: ScopeProduct, ProductID: cola}, StatusPaused},
		{"not started", Promotion{IsActive: true, StartsOn: ptr(date("2026-07-01"))}, StatusScheduled},
		{"finished", Promotion{IsActive: true, EndsOn: ptr(date("2026-06-09"))}, StatusEnded},
		{"last day", Promotion{IsActive: true, EndsOn: ptr(now)}, StatusRunning},
	}
	for _, c := range cases {
		if got := c.promo.Status(now); got != c.want {
			t.Errorf("%s: status = %q, want %q", c.name, got, c.want)
		}
	}
}

func TestTermsReadPlainly(t *testing.T) {
	cases := []struct {
		promo Promotion
		want  string
	}{
		{Promotion{Kind: SalePrice, Price: 249}, "Sale 2.49"},
		{Promotion{Kind: PercentOff, PercentBP: 1250}, "12.5% off"},
		{Promotion{Kind: Bundle, BundleQty: 2, BundlePrice: 500}, "2 for 5.00"},
	}
	for _, c := range cases {
		if got := c.promo.Terms(); got != c.want {
			t.Errorf("Terms() = %q, want %q", got, c.want)
		}
	}

	// A named offer is printed by its name; an unnamed one falls back.
	named := Promotion{Name: "Summer cola", Kind: SalePrice, Price: 249}
	if got := named.Label(); got != "Summer cola" {
		t.Errorf("Label() = %q, want the owner's name", got)
	}
	if got := (Promotion{Kind: SalePrice, Price: 249}).Label(); got != "Sale 2.49" {
		t.Errorf("Label() = %q, want the mechanic", got)
	}
}

func TestWeighedQuantitiesSurviveTheBundleMaths(t *testing.T) {
	// 0.1 + 0.2 does not make 0.3 in binary, and a bundle test must not care.
	promos := []Promotion{bundle(1, crisps, 3, 500)}
	qty := 0.1 + 0.2 + 2.7 // three, near enough
	q := Apply(200, qty, crisps, noCat, date("2026-06-01"), promos)
	if !q.IsPromoted() || q.Total(qty) != 500 {
		t.Errorf("total = %s promoted=%v, want the 5.00 bundle to apply", q.Total(qty), q.IsPromoted())
	}
}
