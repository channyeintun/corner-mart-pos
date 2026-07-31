package store

import (
	"context"
	"strconv"
	"time"

	"github.com/channyeintun/pos/internal/models"
	"github.com/channyeintun/pos/internal/money"
)

// soldStatuses are the sale states that count as revenue.
const soldStatuses = `('completed', 'partial_refund', 'refunded')`

// Totals is the headline set of numbers for a period.
type Totals struct {
	Sales     money.Amount
	Refunds   money.Amount
	Net       money.Amount
	Tax       money.Amount
	Discount  money.Amount
	Cost      money.Amount
	Profit    money.Amount
	Count     int
	Items     float64
	AvgBasket money.Amount
	MarginPct float64
}

// PeriodTotals aggregates sales between two instants.
func (s *Store) PeriodTotals(ctx context.Context, from, to time.Time) (Totals, error) {
	var (
		t                          Totals
		sales, tax, discount, cost int64
		count                      int
		items                      float64
	)
	err := s.db.QueryRowContext(ctx, `
		SELECT COALESCE(SUM(total_cents), 0), COALESCE(SUM(tax_cents), 0),
		       COALESCE(SUM(discount_cents), 0), COALESCE(SUM(cost_cents), 0), COUNT(*),
		       COALESCE((SELECT SUM(i.qty) FROM sale_items i
		                 JOIN sales s2 ON s2.id = i.sale_id
		                 WHERE s2.created_at >= ? AND s2.created_at < ? AND s2.status IN `+soldStatuses+`), 0)
		FROM sales
		WHERE created_at >= ? AND created_at < ? AND status IN `+soldStatuses,
		formatTime(from), formatTime(to), formatTime(from), formatTime(to)).
		Scan(&sales, &tax, &discount, &cost, &count, &items)
	if err != nil {
		return Totals{}, wrap("period totals", err)
	}

	var refunds int64
	if err := s.db.QueryRowContext(ctx,
		`SELECT COALESCE(SUM(total_cents), 0) FROM refunds WHERE created_at >= ? AND created_at < ?`,
		formatTime(from), formatTime(to)).Scan(&refunds); err != nil {
		return Totals{}, wrap("period refunds", err)
	}

	t.Sales = money.Amount(sales)
	t.Refunds = money.Amount(refunds)
	t.Net = t.Sales - t.Refunds
	t.Tax = money.Amount(tax)
	t.Discount = money.Amount(discount)
	t.Cost = money.Amount(cost)
	t.Profit = t.Sales - t.Tax - t.Cost
	t.Count = count
	t.Items = items
	if count > 0 {
		t.AvgBasket = money.Amount(sales / int64(count))
	}
	if t.Sales-t.Tax > 0 {
		t.MarginPct = float64(t.Profit) / float64(t.Sales-t.Tax) * 100
	}
	return t, nil
}

// SeriesPoint is one bucket in a time series.
type SeriesPoint struct {
	Label string
	Time  time.Time
	Value money.Amount
	Count int
}

// SalesSeries buckets sales by hour or by day between two instants.
func (s *Store) SalesSeries(ctx context.Context, from, to time.Time, bucket string) ([]SeriesPoint, error) {
	// SQLite stores UTC; convert to local so "today" lines up with the shop day.
	_, offset := time.Now().Zone()
	shift := strconv.Itoa(offset) + " seconds"

	format := "%Y-%m-%d"
	if bucket == "hour" {
		format = "%Y-%m-%d %H"
	}

	rows, err := s.db.QueryContext(ctx, `
		SELECT strftime(?, datetime(created_at, ?)) AS bucket,
		       COALESCE(SUM(total_cents), 0), COUNT(*)
		FROM sales
		WHERE created_at >= ? AND created_at < ? AND status IN `+soldStatuses+`
		GROUP BY bucket ORDER BY bucket`,
		format, shift, formatTime(from), formatTime(to))
	if err != nil {
		return nil, wrap("sales series", err)
	}
	defer rows.Close()

	var out []SeriesPoint
	for rows.Next() {
		var (
			label string
			value int64
			count int
		)
		if err := rows.Scan(&label, &value, &count); err != nil {
			return nil, wrap("scan series point", err)
		}
		p := SeriesPoint{Label: label, Value: money.Amount(value), Count: count}
		if bucket == "hour" {
			if t, err := time.ParseInLocation("2006-01-02 15", label, time.Local); err == nil {
				p.Time = t
				p.Label = t.Format("3PM")
			}
		} else if t, err := time.ParseInLocation("2006-01-02", label, time.Local); err == nil {
			p.Time = t
			p.Label = t.Format("2 Jan")
		}
		out = append(out, p)
	}
	if err := rows.Err(); err != nil {
		return nil, wrap("iterate series", err)
	}
	return fillSeries(out, from, to, bucket), nil
}

// fillSeries inserts empty buckets for the periods with no sales, so a chart
// shows the shape of a whole day or month rather than only the busy slots.
func fillSeries(points []SeriesPoint, from, to time.Time, bucket string) []SeriesPoint {
	byTime := make(map[time.Time]SeriesPoint, len(points))
	for _, p := range points {
		byTime[p.Time] = p
	}

	step := func(t time.Time) time.Time { return t.AddDate(0, 0, 1) }
	label := func(t time.Time) string { return t.Format("2 Jan") }
	start := time.Date(from.Year(), from.Month(), from.Day(), 0, 0, 0, 0, from.Location())
	if bucket == "hour" {
		step = func(t time.Time) time.Time { return t.Add(time.Hour) }
		label = func(t time.Time) string { return t.Format("3PM") }
		start = from.Truncate(time.Hour)
	}

	// A long window would produce an unreadable number of bars; leave it alone.
	const maxBuckets = 96
	var out []SeriesPoint
	for t := start; t.Before(to); t = step(t) {
		if len(out) >= maxBuckets {
			return points
		}
		if p, ok := byTime[t]; ok {
			out = append(out, p)
			continue
		}
		out = append(out, SeriesPoint{Label: label(t), Time: t})
	}
	if len(out) == 0 {
		return points
	}
	return out
}

// GroupRow is one row of a "sales by X" breakdown.
type GroupRow struct {
	ID      int64
	Label   string
	Color   string
	Qty     float64
	Revenue money.Amount
	Cost    money.Amount
	Profit  money.Amount
	Count   int
	Share   float64
}

// MarginPct returns the row's gross margin as a percentage of revenue.
func (g GroupRow) MarginPct() float64 {
	if g.Revenue == 0 {
		return 0
	}
	return float64(g.Profit) / float64(g.Revenue) * 100
}

// SalesByProduct ranks products by revenue in a period.
func (s *Store) SalesByProduct(ctx context.Context, from, to time.Time, limit int) ([]GroupRow, error) {
	if limit <= 0 {
		limit = 20
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT COALESCE(i.product_id, 0), i.name,
		       SUM(i.qty), SUM(i.total_cents), SUM(CAST(ROUND(i.qty * i.unit_cost_cents) AS INTEGER)), COUNT(DISTINCT i.sale_id)
		FROM sale_items i
		JOIN sales s ON s.id = i.sale_id
		WHERE s.created_at >= ? AND s.created_at < ? AND s.status IN `+soldStatuses+`
		GROUP BY i.name
		ORDER BY SUM(i.total_cents) DESC
		LIMIT `+strconv.Itoa(limit),
		formatTime(from), formatTime(to))
	if err != nil {
		return nil, wrap("sales by product", err)
	}
	return scanGroupRows(rows)
}

// SalesByCategory breaks revenue down by product group.
func (s *Store) SalesByCategory(ctx context.Context, from, to time.Time) ([]GroupRow, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT COALESCE(c.id, 0), COALESCE(c.name, 'Uncategorised'),
		       SUM(i.qty), SUM(i.total_cents), SUM(CAST(ROUND(i.qty * i.unit_cost_cents) AS INTEGER)), COUNT(DISTINCT i.sale_id),
		       COALESCE(c.color, '#64748b')
		FROM sale_items i
		JOIN sales s ON s.id = i.sale_id
		LEFT JOIN products p ON p.id = i.product_id
		LEFT JOIN categories c ON c.id = p.category_id
		WHERE s.created_at >= ? AND s.created_at < ? AND s.status IN `+soldStatuses+`
		GROUP BY c.id
		ORDER BY SUM(i.total_cents) DESC`,
		formatTime(from), formatTime(to))
	if err != nil {
		return nil, wrap("sales by category", err)
	}
	defer rows.Close()

	var (
		out   []GroupRow
		total money.Amount
	)
	for rows.Next() {
		var (
			g             GroupRow
			revenue, cost int64
		)
		if err := rows.Scan(&g.ID, &g.Label, &g.Qty, &revenue, &cost, &g.Count, &g.Color); err != nil {
			return nil, wrap("scan category row", err)
		}
		g.Revenue = money.Amount(revenue)
		g.Cost = money.Amount(cost)
		g.Profit = g.Revenue - g.Cost
		total += g.Revenue
		out = append(out, g)
	}
	if err := rows.Err(); err != nil {
		return nil, wrap("iterate category rows", err)
	}
	for i := range out {
		if total > 0 {
			out[i].Share = float64(out[i].Revenue) / float64(total) * 100
		}
	}
	return out, nil
}

// SalesByCashier breaks revenue down by the staff member who rang it up.
func (s *Store) SalesByCashier(ctx context.Context, from, to time.Time) ([]GroupRow, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT s.user_id, COALESCE(u.name, 'Unknown'), 0,
		       SUM(s.total_cents), SUM(s.cost_cents), COUNT(*)
		FROM sales s
		LEFT JOIN users u ON u.id = s.user_id
		WHERE s.created_at >= ? AND s.created_at < ? AND s.status IN `+soldStatuses+`
		GROUP BY s.user_id
		ORDER BY SUM(s.total_cents) DESC`,
		formatTime(from), formatTime(to))
	if err != nil {
		return nil, wrap("sales by cashier", err)
	}
	return scanGroupRows(rows)
}

// SalesByPaymentMethod breaks tenders down by type. Change handed back comes
// off the cash line, so the columns add up to what was actually taken.
func (s *Store) SalesByPaymentMethod(ctx context.Context, from, to time.Time) ([]GroupRow, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT 0, COALESCE(pm.name, p.method), 0,
		       SUM(p.amount_cents - CASE WHEN COALESCE(pm.is_cash, 0) = 1 THEN s.change_cents ELSE 0 END),
		       0, COUNT(*)
		FROM payments p
		JOIN sales s ON s.id = p.sale_id
		LEFT JOIN payment_methods pm ON pm.code = p.method
		WHERE s.created_at >= ? AND s.created_at < ? AND s.status IN `+soldStatuses+`
		GROUP BY p.method
		ORDER BY 4 DESC`,
		formatTime(from), formatTime(to))
	if err != nil {
		return nil, wrap("sales by payment method", err)
	}
	rowsOut, err := scanGroupRows(rows)
	if err != nil {
		return nil, err
	}
	var total money.Amount
	for _, r := range rowsOut {
		total += r.Revenue
	}
	for i := range rowsOut {
		rowsOut[i].Profit = 0
		if total > 0 {
			rowsOut[i].Share = float64(rowsOut[i].Revenue) / float64(total) * 100
		}
	}
	return rowsOut, nil
}

func scanGroupRows(rows interface {
	Next() bool
	Scan(...any) error
	Err() error
	Close() error
}) ([]GroupRow, error) {
	defer rows.Close()
	var (
		out   []GroupRow
		total money.Amount
	)
	for rows.Next() {
		var (
			g             GroupRow
			revenue, cost int64
		)
		if err := rows.Scan(&g.ID, &g.Label, &g.Qty, &revenue, &cost, &g.Count); err != nil {
			return nil, wrap("scan group row", err)
		}
		g.Revenue = money.Amount(revenue)
		g.Cost = money.Amount(cost)
		g.Profit = g.Revenue - g.Cost
		total += g.Revenue
		out = append(out, g)
	}
	if err := rows.Err(); err != nil {
		return nil, wrap("iterate group rows", err)
	}
	for i := range out {
		if total > 0 {
			out[i].Share = float64(out[i].Revenue) / float64(total) * 100
		}
	}
	return out, nil
}

// TaxRow is one line of the tax report.
type TaxRow struct {
	RateBP int64
	Net    money.Amount
	Tax    money.Amount
	Gross  money.Amount
	Count  int
}

// Percent renders the rate for display.
func (t TaxRow) Percent() string { return money.FormatRate(t.RateBP) }

// TaxReport summarises tax collected per rate.
func (s *Store) TaxReport(ctx context.Context, from, to time.Time) ([]TaxRow, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT i.tax_rate_bp, SUM(i.total_cents), SUM(i.tax_cents), COUNT(DISTINCT i.sale_id)
		FROM sale_items i
		JOIN sales s ON s.id = i.sale_id
		WHERE s.created_at >= ? AND s.created_at < ? AND s.status IN `+soldStatuses+`
		GROUP BY i.tax_rate_bp ORDER BY i.tax_rate_bp`,
		formatTime(from), formatTime(to))
	if err != nil {
		return nil, wrap("tax report", err)
	}
	defer rows.Close()

	var out []TaxRow
	for rows.Next() {
		var (
			t        TaxRow
			net, tax int64
		)
		if err := rows.Scan(&t.RateBP, &net, &tax, &t.Count); err != nil {
			return nil, wrap("scan tax row", err)
		}
		t.Net = money.Amount(net)
		t.Tax = money.Amount(tax)
		t.Gross = t.Net + t.Tax
		out = append(out, t)
	}
	return out, wrap("iterate tax rows", rows.Err())
}

// InventoryValue is the on-hand stock valuation.
type InventoryValue struct {
	AtCost     money.Amount
	AtRetail   money.Amount
	Units      float64
	SKUs       int
	LowStock   int
	OutOfStock int
}

// InventoryValuation totals the value of stock on hand.
func (s *Store) InventoryValuation(ctx context.Context) (InventoryValue, error) {
	var (
		v            InventoryValue
		cost, retail int64
	)
	err := s.db.QueryRowContext(ctx, `
		SELECT COALESCE(SUM(CAST(ROUND(stock_qty * cost_cents) AS INTEGER)), 0),
		       COALESCE(SUM(CAST(ROUND(stock_qty * price_cents) AS INTEGER)), 0),
		       COALESCE(SUM(stock_qty), 0),
		       COUNT(*),
		       COALESCE(SUM(CASE WHEN reorder_level > 0 AND stock_qty <= reorder_level THEN 1 ELSE 0 END), 0),
		       COALESCE(SUM(CASE WHEN stock_qty <= 0 THEN 1 ELSE 0 END), 0)
		FROM products WHERE is_active = 1 AND track_stock = 1`).
		Scan(&cost, &retail, &v.Units, &v.SKUs, &v.LowStock, &v.OutOfStock)
	if err != nil {
		return InventoryValue{}, wrap("inventory valuation", err)
	}
	v.AtCost = money.Amount(cost)
	v.AtRetail = money.Amount(retail)
	return v, nil
}

// DeadStock lists tracked products with stock that have not sold recently.
func (s *Store) DeadStock(ctx context.Context, since time.Time, limit int) ([]models.Product, error) {
	if limit <= 0 {
		limit = 50
	}
	rows, err := s.db.QueryContext(ctx, productSelect+`
		WHERE p.is_active = 1 AND p.track_stock = 1 AND p.stock_qty > 0
		  AND NOT EXISTS (
		      SELECT 1 FROM sale_items i JOIN sales s2 ON s2.id = i.sale_id
		      WHERE i.product_id = p.id AND s2.created_at >= ? AND s2.status IN `+soldStatuses+`)
		ORDER BY p.stock_qty * p.cost_cents DESC
		LIMIT `+strconv.Itoa(limit), formatTime(since))
	if err != nil {
		return nil, wrap("dead stock", err)
	}
	defer rows.Close()

	var out []models.Product
	for rows.Next() {
		p, err := scanProduct(rows)
		if err != nil {
			return nil, wrap("scan dead stock", err)
		}
		out = append(out, p)
	}
	return out, wrap("iterate dead stock", rows.Err())
}

// WasteRow summarises stock written off in a period.
type WasteRow struct {
	ProductID int64
	Name      string
	Qty       float64
	Value     money.Amount
}

// WasteReport totals spoilage and write-offs by product.
func (s *Store) WasteReport(ctx context.Context, from, to time.Time) ([]WasteRow, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT m.product_id, COALESCE(p.name, 'Deleted product'),
		       -SUM(m.qty_delta), -SUM(CAST(ROUND(m.qty_delta * COALESCE(NULLIF(m.unit_cost_cents, 0), p.cost_cents)) AS INTEGER))
		FROM stock_movements m
		LEFT JOIN products p ON p.id = m.product_id
		WHERE m.kind = 'waste' AND m.created_at >= ? AND m.created_at < ?
		GROUP BY m.product_id ORDER BY 4 DESC`,
		formatTime(from), formatTime(to))
	if err != nil {
		return nil, wrap("waste report", err)
	}
	defer rows.Close()

	var out []WasteRow
	for rows.Next() {
		var (
			w     WasteRow
			value int64
		)
		if err := rows.Scan(&w.ProductID, &w.Name, &w.Qty, &value); err != nil {
			return nil, wrap("scan waste row", err)
		}
		w.Value = money.Amount(value)
		out = append(out, w)
	}
	return out, wrap("iterate waste rows", rows.Err())
}

// Dashboard is everything the home screen shows.
type Dashboard struct {
	Today       Totals
	Yesterday   Totals
	Week        Totals
	Month       Totals
	Hourly      []SeriesPoint
	TopProducts []GroupRow
	Categories  []GroupRow
	LowStock    []models.Product
	Inventory   InventoryValue
	RecentSales []models.Sale
	OpenShift   *models.Shift
	PeakHour    string
	SalesDelta  float64
}

// Dashboard assembles the home screen in one call.
func (s *Store) Dashboard(ctx context.Context) (Dashboard, error) {
	now := time.Now()
	todayStart := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	var d Dashboard
	var err error

	if d.Today, err = s.PeriodTotals(ctx, todayStart, todayStart.AddDate(0, 0, 1)); err != nil {
		return d, err
	}
	if d.Yesterday, err = s.PeriodTotals(ctx, todayStart.AddDate(0, 0, -1), todayStart); err != nil {
		return d, err
	}
	if d.Week, err = s.PeriodTotals(ctx, todayStart.AddDate(0, 0, -6), todayStart.AddDate(0, 0, 1)); err != nil {
		return d, err
	}
	if d.Month, err = s.PeriodTotals(ctx, todayStart.AddDate(0, 0, -29), todayStart.AddDate(0, 0, 1)); err != nil {
		return d, err
	}
	if d.Hourly, err = s.SalesSeries(ctx, todayStart, todayStart.AddDate(0, 0, 1), "hour"); err != nil {
		return d, err
	}
	if d.TopProducts, err = s.SalesByProduct(ctx, todayStart.AddDate(0, 0, -6), todayStart.AddDate(0, 0, 1), 8); err != nil {
		return d, err
	}
	if d.Categories, err = s.SalesByCategory(ctx, todayStart.AddDate(0, 0, -6), todayStart.AddDate(0, 0, 1)); err != nil {
		return d, err
	}
	if d.LowStock, err = s.Products(ctx, ProductFilter{Stock: "low", Sort: "stock", Limit: 8}); err != nil {
		return d, err
	}
	if d.Inventory, err = s.InventoryValuation(ctx); err != nil {
		return d, err
	}
	if d.RecentSales, err = s.Sales(ctx, SaleFilter{Limit: 6}); err != nil {
		return d, err
	}
	if shift, err := s.AnyOpenShift(ctx); err == nil {
		d.OpenShift = &shift
	}

	var peak SeriesPoint
	for _, p := range d.Hourly {
		if p.Value > peak.Value {
			peak = p
		}
	}
	d.PeakHour = peak.Label
	if d.Yesterday.Sales > 0 {
		d.SalesDelta = (float64(d.Today.Sales) - float64(d.Yesterday.Sales)) / float64(d.Yesterday.Sales) * 100
	} else if d.Today.Sales > 0 {
		d.SalesDelta = 100
	}
	return d, nil
}
