package store

import (
	"context"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/channyeintun/pos/internal/models"
	"github.com/channyeintun/pos/internal/money"
)

// Replenishment: deciding what to buy, and how much.
//
// The whole calculation is four numbers a shopkeeper already has in their head,
// and it is written out here rather than buried in SQL so it can be read,
// argued with, and shown on the screen next to its own answer:
//
//	rate   = what sold in the last N days ÷ N          (units a day)
//	cover  = stock on hand ÷ rate                      (days before it runs out)
//	target = rate × (lead time + cover to buy)         (where we want to be)
//	order  = target − (on hand + already on order)     (what to put on the order)
//
// Two deliberate omissions. There is no forecasting: a corner shop's sales are
// noisy and a trailing average is honest about it where a trend line would
// invent confidence nobody has. And nothing is seasonal — the owner is standing
// right there and knows it is Christmas.
//
// The one thing the arithmetic must not do is order the same thing twice, which
// is why quantities already on an open purchase order are subtracted before
// anything else happens.

// Why a product is on the worksheet. Shown next to the line, because "order 24
// of these" is only useful if the owner can see what prompted it.
const (
	// ReasonOutOfStock: nothing on the shelf. Nothing else matters.
	ReasonOutOfStock = "out_of_stock"
	// ReasonBelowLevel: at or under the reorder level the owner set.
	ReasonBelowLevel = "below_level"
	// ReasonRunsOut: selling fast enough to run out before a delivery lands.
	ReasonRunsOut = "runs_out"
)

// ReplenishRow is one product on the reorder worksheet.
type ReplenishRow struct {
	Product models.Product

	OnHand       float64
	OnOrder      float64
	ReorderLevel float64

	// SoldQty is net of refunds over WindowDays, so a returned case does not
	// look like demand.
	SoldQty    float64
	WindowDays int
	DailyRate  float64
	WeeklyRate float64

	// DaysOfCover is how long the shelf lasts at the current rate. It is -1 when
	// nothing has sold, because "infinite cover" and "zero demand" are the same
	// fact and pretending otherwise puts a misleading number on the screen.
	DaysOfCover float64

	TargetQty  float64
	SuggestQty float64
	Reason     string

	UnitCost money.Amount
	LineCost money.Amount

	SupplierID   int64
	SupplierName string
}

// HasSupplier reports whether the line can be turned into an order as it
// stands. A product with no supplier can still be looked at; it just cannot be
// ordered from anyone until someone says who sells it.
func (r ReplenishRow) HasSupplier() bool { return r.SupplierID != 0 }

// NeverSold reports that nothing moved in the whole lookback window.
func (r ReplenishRow) NeverSold() bool { return r.SoldQty <= 0 }

// IsOutOfStock reports an empty shelf.
func (r ReplenishRow) IsOutOfStock() bool { return r.OnHand <= 0 }

// ReplenishFilter narrows the worksheet.
type ReplenishFilter struct {
	SupplierID int64
	Search     string
	// IncludeAll drops the "does this need reordering" test and lists every
	// tracked product, so the owner can add something to an order that the
	// arithmetic did not ask for.
	IncludeAll bool
}

// ReplenishPlan is the worksheet and the arithmetic behind it.
type ReplenishPlan struct {
	Rows []ReplenishRow

	WindowDays int
	LeadDays   int
	CoverDays  int

	// Totals across the rows, for the header.
	Cost       money.Amount
	Suppliers  int
	OutOfStock int
	NoSupplier int
}

// Replenishment works out what to buy.
//
// It reads every tracked product once, then two small aggregates — what sold,
// and what is already on order — and does the arithmetic in Go. A convenience
// store has hundreds of products, not millions, and the reason to keep this out
// of SQL is that the calculation is the interesting part and it should be
// readable in one place.
func (s *Store) Replenishment(ctx context.Context, f ReplenishFilter) (ReplenishPlan, error) {
	settings, err := s.Settings(ctx)
	if err != nil {
		return ReplenishPlan{}, err
	}
	plan := ReplenishPlan{
		WindowDays: settings.ReplenishWindowDays,
		LeadDays:   settings.ReplenishLeadDays,
		CoverDays:  settings.ReplenishCoverDays,
	}

	products, err := s.Products(ctx, ProductFilter{
		SupplierID: f.SupplierID,
		Search:     f.Search,
		Sort:       "stock",
	})
	if err != nil {
		return ReplenishPlan{}, err
	}

	since := time.Now().AddDate(0, 0, -plan.WindowDays)
	sold, err := s.soldQtyByProduct(ctx, since)
	if err != nil {
		return ReplenishPlan{}, err
	}
	onOrder, err := s.onOrderByProduct(ctx)
	if err != nil {
		return ReplenishPlan{}, err
	}

	suppliers := map[int64]bool{}
	for _, p := range products {
		if !p.TrackStock {
			continue // services and open-price keys have nothing to reorder
		}
		row := buildReplenishRow(p, sold[p.ID], onOrder[p.ID], plan)
		if row.Reason == "" && !f.IncludeAll {
			continue
		}
		plan.Rows = append(plan.Rows, row)
		plan.Cost += row.LineCost
		if row.HasSupplier() {
			suppliers[row.SupplierID] = true
		} else {
			plan.NoSupplier++
		}
		if row.IsOutOfStock() {
			plan.OutOfStock++
		}
	}
	plan.Suppliers = len(suppliers)

	// Emptiest shelves first, then the ones closest to running out, then by
	// name so the list does not shuffle between refreshes.
	sort.SliceStable(plan.Rows, func(i, j int) bool {
		a, b := plan.Rows[i], plan.Rows[j]
		if a.IsOutOfStock() != b.IsOutOfStock() {
			return a.IsOutOfStock()
		}
		if a.DaysOfCover != b.DaysOfCover {
			return coverRank(a.DaysOfCover) < coverRank(b.DaysOfCover)
		}
		return strings.ToLower(a.Product.Name) < strings.ToLower(b.Product.Name)
	})
	return plan, nil
}

// coverRank sorts "no sales at all" last rather than first, since a product
// nobody buys is the least urgent thing on the list.
func coverRank(days float64) float64 {
	if days < 0 {
		return math.MaxFloat64
	}
	return days
}

// buildReplenishRow is the calculation, for one product.
func buildReplenishRow(p models.Product, sold, onOrder float64, plan ReplenishPlan) ReplenishRow {
	row := ReplenishRow{
		Product:      p,
		OnHand:       p.StockQty,
		OnOrder:      onOrder,
		ReorderLevel: p.ReorderLevel,
		SoldQty:      sold,
		WindowDays:   plan.WindowDays,
		DaysOfCover:  -1,
		UnitCost:     p.Cost,
		SupplierID:   p.SupplierID,
		SupplierName: p.SupplierName,
	}
	if sold > 0 && plan.WindowDays > 0 {
		row.DailyRate = sold / float64(plan.WindowDays)
		// Rounded, because it is only ever read: "10.7 a week" is a fact a
		// shopkeeper can use and "10.733 a week" is false precision about a
		// number that was noisy to begin with.
		row.WeeklyRate = math.Round(row.DailyRate*70) / 10
		if p.StockQty > 0 {
			row.DaysOfCover = math.Round(p.StockQty/row.DailyRate*10) / 10
		} else {
			row.DaysOfCover = 0
		}
	}

	available := p.StockQty + onOrder

	// Why this line is here — first match wins, worst news first.
	switch {
	case p.StockQty <= 0:
		row.Reason = ReasonOutOfStock
	case p.ReorderLevel > 0 && available <= p.ReorderLevel:
		row.Reason = ReasonBelowLevel
	case row.DailyRate > 0 && available/row.DailyRate < float64(plan.LeadDays):
		// It will be gone before anything ordered today could arrive.
		row.Reason = ReasonRunsOut
	}

	// Where we want the shelf to be once the delivery lands: enough to cover the
	// wait plus the period until the next order, and never below the level the
	// owner set by hand.
	row.TargetQty = math.Max(p.ReorderLevel, row.DailyRate*float64(plan.LeadDays+plan.CoverDays))

	if row.Reason == "" {
		return row // healthy: shown only when the owner asks for everything
	}

	need := row.TargetQty - available
	if need <= 0 {
		if available > 0 {
			// An empty shelf with a delivery already on its way is worth
			// seeing, but it is not worth ordering again. The row stays on the
			// worksheet with nothing to buy, so the owner can see the gap and
			// see that it is already dealt with.
			return row
		}
		// Nothing on hand, nothing coming, and no history to size an order
		// from. One is the smallest honest answer; the pack rounding below
		// turns it into whatever the supplier actually sells.
		need = 1
	}
	// Reorder quantity is the pack the supplier sells: a case of 24 cannot be
	// ordered as 11, so round up to whole cases.
	if p.ReorderQty > 0 {
		need = math.Ceil(need/p.ReorderQty) * p.ReorderQty
	} else {
		need = math.Ceil(need)
	}
	row.SuggestQty = need
	row.LineCost = p.Cost.Mul(need)
	return row
}

// soldQtyByProduct totals units sold per product since an instant, net of
// anything handed back.
func (s *Store) soldQtyByProduct(ctx context.Context, since time.Time) (map[int64]float64, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT i.product_id, SUM(i.qty - i.refunded_qty)
		FROM sale_items i
		JOIN sales s ON s.id = i.sale_id
		WHERE i.product_id IS NOT NULL AND s.created_at >= ? AND s.status IN `+soldStatuses+`
		GROUP BY i.product_id`, formatTime(since))
	if err != nil {
		return nil, wrap("sold quantities", err)
	}
	defer rows.Close()

	out := map[int64]float64{}
	for rows.Next() {
		var (
			id  int64
			qty float64
		)
		if err := rows.Scan(&id, &qty); err != nil {
			return nil, wrap("scan sold quantity", err)
		}
		if qty > 0 {
			out[id] = qty
		}
	}
	return out, wrap("iterate sold quantities", rows.Err())
}

// onOrderByProduct totals what is on open purchase orders and not yet received.
// Subtracting it is what stops the worksheet ordering the same case twice
// because last week's delivery has not turned up yet.
func (s *Store) onOrderByProduct(ctx context.Context) (map[int64]float64, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT i.product_id, SUM(i.qty_ordered - i.qty_received)
		FROM purchase_order_items i
		JOIN purchase_orders po ON po.id = i.po_id
		WHERE po.status IN ('draft', 'ordered', 'partial') AND i.qty_ordered > i.qty_received
		GROUP BY i.product_id`)
	if err != nil {
		return nil, wrap("outstanding order quantities", err)
	}
	defer rows.Close()

	out := map[int64]float64{}
	for rows.Next() {
		var (
			id  int64
			qty float64
		)
		if err := rows.Scan(&id, &qty); err != nil {
			return nil, wrap("scan outstanding quantity", err)
		}
		out[id] = qty
	}
	return out, wrap("iterate outstanding quantities", rows.Err())
}

// OnOrder reports how many units of one product are on open purchase orders,
// for the product page.
func (s *Store) OnOrder(ctx context.Context, productID int64) (float64, error) {
	var qty float64
	err := s.db.QueryRowContext(ctx, `
		SELECT COALESCE(SUM(i.qty_ordered - i.qty_received), 0)
		FROM purchase_order_items i
		JOIN purchase_orders po ON po.id = i.po_id
		WHERE i.product_id = ? AND po.status IN ('draft', 'ordered', 'partial')`,
		productID).Scan(&qty)
	if qty < 0 {
		qty = 0
	}
	return qty, wrap("on order", err)
}

// PurchasingStatus is the "where do my orders stand" summary for the owner.
type PurchasingStatus struct {
	OpenOrders    int
	OpenValue     money.Amount
	AwaitingLines int
	AwaitingUnits float64
	Overdue       int
	DueToday      int
	ReceivedValue money.Amount // received in the last 30 days
	NeedsReorder  int
	OutOfStock    int
}

// PurchasingStatus summarises open orders and what is waiting on them.
func (s *Store) PurchasingStatus(ctx context.Context) (PurchasingStatus, error) {
	var st PurchasingStatus

	today := time.Now().Format("2006-01-02")
	var openValue int64
	err := s.db.QueryRowContext(ctx, `
		SELECT COUNT(*), COALESCE(SUM(total_cents), 0),
		       COALESCE(SUM(CASE WHEN expected_at IS NOT NULL AND SUBSTR(expected_at, 1, 10) < ? THEN 1 ELSE 0 END), 0),
		       COALESCE(SUM(CASE WHEN expected_at IS NOT NULL AND SUBSTR(expected_at, 1, 10) = ? THEN 1 ELSE 0 END), 0)
		FROM purchase_orders
		WHERE status IN ('draft', 'ordered', 'partial')`, today, today).
		Scan(&st.OpenOrders, &openValue, &st.Overdue, &st.DueToday)
	if err != nil {
		return PurchasingStatus{}, wrap("open purchase orders", err)
	}
	st.OpenValue = money.Amount(openValue)

	err = s.db.QueryRowContext(ctx, `
		SELECT COUNT(*), COALESCE(SUM(i.qty_ordered - i.qty_received), 0)
		FROM purchase_order_items i
		JOIN purchase_orders po ON po.id = i.po_id
		WHERE po.status IN ('draft', 'ordered', 'partial') AND i.qty_ordered > i.qty_received`).
		Scan(&st.AwaitingLines, &st.AwaitingUnits)
	if err != nil {
		return PurchasingStatus{}, wrap("awaiting delivery", err)
	}

	var received int64
	err = s.db.QueryRowContext(ctx, `
		SELECT COALESCE(SUM(CAST(ROUND(qty_delta * unit_cost_cents) AS INTEGER)), 0)
		FROM stock_movements
		WHERE kind = 'receive' AND created_at >= ?`,
		formatTime(time.Now().AddDate(0, 0, -30))).Scan(&received)
	if err != nil {
		return PurchasingStatus{}, wrap("recently received value", err)
	}
	st.ReceivedValue = money.Amount(received)

	// The worksheet is the authority on what needs reordering, so the headline
	// count and the list underneath it can never disagree.
	plan, err := s.Replenishment(ctx, ReplenishFilter{})
	if err != nil {
		return PurchasingStatus{}, err
	}
	st.NeedsReorder = len(plan.Rows)
	st.OutOfStock = plan.OutOfStock
	return st, nil
}
