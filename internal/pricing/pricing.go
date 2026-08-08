// Package pricing decides what a basket line is charged.
//
// It is deliberately a package of its own, with no database and no HTTP in it:
// the question "why did this line cost that" has exactly one answer, and it is
// readable here in full. The store calls Apply when a line is added, when its
// quantity changes, and once more at checkout, so the price charged is always
// the price the rules gave at the moment of sale.
//
// # Precedence
//
// Several offers can be aimed at the same product — a category-wide 10% off and
// a sale price on one line of it, say. Exactly one of them prices the line;
// they never stack, because a shopkeeper cannot explain a stacked discount to a
// customer at the counter and neither can a receipt. The winner is chosen by
// working down this list until one candidate is left:
//
//  1. Only live promotions are candidates: active, inside their date window,
//     aimed at this product or its category, and actually cheaper than the
//     shelf price for the quantity being sold.
//  2. The cheapest line total for the customer wins. This is the rule shoppers
//     already assume, and it is the only one that cannot embarrass the shop.
//  3. Tie: the more specific offer wins — a promotion aimed at this product
//     beats one aimed at its whole category.
//  4. Tie: the higher priority number wins. That is the owner's manual
//     tie-break for the rare case where two offers really are worth the same.
//  5. Tie: the promotion created most recently wins, so re-entering an offer
//     replaces the old one rather than leaving the outcome to chance.
//
// A price or discount typed in by a person is not part of this at all. It
// replaces the promotion on that line outright, because the person at the
// counter looking at the customer is the final authority on what to charge.
package pricing

import (
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/channyeintun/pos/internal/money"
)

// Promotion kinds.
const (
	// SalePrice charges a fixed price per unit while the promotion runs.
	SalePrice = "sale_price"
	// PercentOff takes a percentage off the line.
	PercentOff = "percent_off"
	// Bundle sells a multiple for a fixed price: "2 for 5.00".
	Bundle = "bundle"
)

// Promotion scopes.
const (
	ScopeProduct  = "product"
	ScopeCategory = "category"
)

// Promotion lifecycle states, as the backoffice shows them.
const (
	StatusRunning   = "running"
	StatusScheduled = "scheduled"
	StatusEnded     = "ended"
	StatusPaused    = "paused"
)

// epsilon absorbs the float error in a quantity. Quantities are floats because
// loose goods are weighed; three units must never fail a ">= 3" test because
// the arithmetic that produced them landed on 2.9999999999999996.
const epsilon = 1e-9

// Promotion is one offer as the pricing rules see it.
type Promotion struct {
	ID    int64
	Name  string
	Kind  string
	Scope string

	// Exactly one of these is set, matching Scope.
	ProductID  int64
	CategoryID int64

	Price       money.Amount // SalePrice: the unit price to charge
	PercentBP   int64        // PercentOff: basis points, 1500 = 15%
	BundleQty   float64      // Bundle: how many
	BundlePrice money.Amount // Bundle: for how much

	// Inclusive local calendar dates. Nil means unbounded on that side.
	StartsOn *time.Time
	EndsOn   *time.Time

	Priority int
	IsActive bool
}

// day flattens an instant to the calendar day it falls on, so a promotion that
// ends "on the 5th" is still running at five to midnight on the 5th.
func day(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
}

// Scheduled reports whether a date falls inside the promotion's window,
// ignoring whether it is switched on.
func (p Promotion) Scheduled(on time.Time) bool {
	d := day(on)
	if p.StartsOn != nil && d.Before(day(*p.StartsOn)) {
		return false
	}
	if p.EndsOn != nil && d.After(day(*p.EndsOn)) {
		return false
	}
	return true
}

// Live reports whether the promotion should be pricing sales on a given date.
func (p Promotion) Live(on time.Time) bool { return p.IsActive && p.Scheduled(on) }

// Status is the lifecycle state to show the owner.
func (p Promotion) Status(on time.Time) string {
	switch {
	case !p.IsActive:
		return StatusPaused
	case p.EndsOn != nil && day(on).After(day(*p.EndsOn)):
		return StatusEnded
	case p.StartsOn != nil && day(on).Before(day(*p.StartsOn)):
		return StatusScheduled
	default:
		return StatusRunning
	}
}

// Applies reports whether the promotion is aimed at this product, either
// directly or through its category.
func (p Promotion) Applies(productID, categoryID int64) bool {
	switch p.Scope {
	case ScopeProduct:
		return p.ProductID != 0 && p.ProductID == productID
	case ScopeCategory:
		return p.CategoryID != 0 && p.CategoryID == categoryID
	}
	return false
}

// Terms renders the mechanic without a currency symbol, for a stored label or a
// log line. Screens compose their own wording from the fields, so they can be
// translated and put the shop's currency in the right place.
func (p Promotion) Terms() string {
	switch p.Kind {
	case SalePrice:
		return "Sale " + p.Price.String()
	case PercentOff:
		return money.FormatRate(p.PercentBP) + "% off"
	case Bundle:
		return formatQty(p.BundleQty) + " for " + p.BundlePrice.String()
	}
	return p.Kind
}

// Label is what a receipt prints for this promotion: the owner's own name for
// the offer, because that is what they will look for in a report, and the bare
// mechanic only if they never gave it one.
func (p Promotion) Label() string {
	if name := strings.TrimSpace(p.Name); name != "" {
		return name
	}
	return p.Terms()
}

// Quote is the outcome of pricing one line: what each unit costs, what it would
// have cost, and how much came off the line as a whole.
//
// Two shapes of saving, because they read differently to a customer. A sale
// price replaces the unit price, so the shelf edge and the receipt agree at
// "1.79 each". A percentage or a bundle leaves the unit price alone and takes
// money off the line, so the receipt can show the offer doing its work.
type Quote struct {
	UnitPrice   money.Amount
	ListPrice   money.Amount
	Discount    money.Amount
	PromotionID int64
	Label       string
}

// List is the quote for a line that nothing is running on.
func List(list money.Amount) Quote { return Quote{UnitPrice: list, ListPrice: list} }

// Total is what the line comes to before tax and any basket-wide discount.
func (q Quote) Total(qty float64) money.Amount {
	total := q.UnitPrice.Mul(qty) - q.Discount
	if total < 0 {
		return money.Zero
	}
	return total
}

// Saving is how much less the customer pays than the shelf price.
func (q Quote) Saving(qty float64) money.Amount {
	saving := q.ListPrice.Mul(qty) - q.Total(qty)
	if saving < 0 {
		return money.Zero
	}
	return saving
}

// IsPromoted reports whether a promotion priced this line.
func (q Quote) IsPromoted() bool { return q.PromotionID != 0 }

// Apply prices one line from the shelf price, the quantity, and every promotion
// the shop has. It returns the list price unchanged when nothing applies, so a
// caller never has to ask whether a promotion was found before using the result.
//
// Promotions that would cost the customer more than the shelf price are
// discarded rather than applied: a sale price left behind after a cost rise
// must not quietly become a price rise.
func Apply(list money.Amount, qty float64, productID, categoryID int64, on time.Time, promos []Promotion) Quote {
	best := List(list)
	var winner Promotion

	for _, p := range promos {
		if !p.Live(on) || !p.Applies(productID, categoryID) {
			continue
		}
		q, ok := p.quote(list, qty)
		if !ok {
			continue
		}
		if !best.IsPromoted() || beats(q, p, best, winner, qty) {
			best, winner = q, p
		}
	}
	return best
}

// beats applies the precedence rules from the package comment, in order.
func beats(candidate Quote, cp Promotion, champion Quote, wp Promotion, qty float64) bool {
	if cTotal, wTotal := candidate.Total(qty), champion.Total(qty); cTotal != wTotal {
		return cTotal < wTotal // cheapest for the customer
	}
	if isSpecific(cp) != isSpecific(wp) {
		return isSpecific(cp) // the offer aimed at this product, not the group
	}
	if cp.Priority != wp.Priority {
		return cp.Priority > wp.Priority // the owner's tie-break
	}
	return cp.ID > wp.ID // the newer of two offers worth the same
}

func isSpecific(p Promotion) bool { return p.Scope == ScopeProduct }

// quote works out what one promotion does to a line, reporting false when it
// does nothing worth doing.
func (p Promotion) quote(list money.Amount, qty float64) (Quote, bool) {
	if qty <= 0 || list <= 0 {
		return Quote{}, false
	}
	out := Quote{UnitPrice: list, ListPrice: list, PromotionID: p.ID, Label: p.Label()}

	switch p.Kind {
	case SalePrice:
		if p.Price < 0 || p.Price >= list {
			return Quote{}, false
		}
		out.UnitPrice = p.Price
		return out, true

	case PercentOff:
		if p.PercentBP <= 0 {
			return Quote{}, false
		}
		rate := min(p.PercentBP, 10000) // never hand back more than the line is worth
		out.Discount = list.Mul(qty).Pct(rate)
		if out.Discount <= 0 {
			return Quote{}, false
		}
		return out, true

	case Bundle:
		if p.BundleQty < 1 || p.BundlePrice < 0 || qty+epsilon < p.BundleQty {
			return Quote{}, false
		}
		bundles := math.Floor((qty + epsilon) / p.BundleQty)
		loose := qty - bundles*p.BundleQty
		if loose < epsilon {
			loose = 0
		}
		out.Discount = list.Mul(qty) - (p.BundlePrice.Mul(bundles) + list.Mul(loose))
		if out.Discount <= 0 {
			return Quote{}, false
		}
		return out, true
	}
	return Quote{}, false
}

// Shelf is what a register tile or a shelf ticket should say about a product:
// the price of one unit right now, and the offer worth naming.
//
// It is not the same question Apply answers. A "2 for 5.00" changes nothing
// about buying one, so it leaves the price alone — but it is still the thing
// the customer wants to see on the tile, so it comes back as the label.
func Shelf(list money.Amount, productID, categoryID int64, on time.Time, promos []Promotion) (Quote, Promotion, bool) {
	single := Apply(list, 1, productID, categoryID, on, promos)
	if single.IsPromoted() {
		for _, p := range promos {
			if p.ID == single.PromotionID {
				return single, p, true
			}
		}
		return single, Promotion{}, false
	}

	// Nothing moves the price of one, so advertise the best multi-buy instead.
	var (
		best     Promotion
		bestUnit money.Amount
		found    bool
	)
	for _, p := range promos {
		if p.Kind != Bundle || !p.Live(on) || !p.Applies(productID, categoryID) {
			continue
		}
		q, ok := p.quote(list, p.BundleQty)
		if !ok {
			continue
		}
		unit := money.Amount(math.Round(float64(q.Total(p.BundleQty)) / p.BundleQty))
		switch {
		case !found, unit < bestUnit:
			best, bestUnit, found = p, unit, true
		case unit == bestUnit && beats(q, p, q, best, p.BundleQty):
			best = p
		}
	}
	if found {
		single.Label = best.Label()
	}
	return single, best, found
}

// formatQty drops trailing zeros so a bundle of 2 reads "2", not "2.000".
func formatQty(v float64) string {
	if v == math.Trunc(v) && math.Abs(v) < 1e15 {
		return strconv.FormatInt(int64(v), 10)
	}
	return strings.TrimRight(strings.TrimRight(strconv.FormatFloat(v, 'f', 3, 64), "0"), ".")
}
