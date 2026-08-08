package store

import (
	"context"
	"database/sql"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/channyeintun/pos/internal/models"
	"github.com/channyeintun/pos/internal/money"
	"github.com/channyeintun/pos/internal/pricing"
)

// Promotions are read constantly — every register grid render, every scan, every
// line the cashier touches — and written a handful of times a month. Everything
// here is therefore shaped around cheap reads: one small query returns every
// live offer, and the matching happens in Go through internal/pricing, which is
// the only place the rules exist.

const promotionSelect = `
	SELECT pr.id, pr.name, pr.kind, pr.scope,
	       COALESCE(pr.product_id, 0), COALESCE(p.name, ''),
	       COALESCE(pr.category_id, 0), COALESCE(c.name, ''),
	       pr.price_cents, pr.percent_bp, pr.bundle_qty, pr.bundle_price_cents,
	       pr.starts_on, pr.ends_on, pr.priority, pr.is_active, pr.notes,
	       pr.created_at, pr.updated_at
	FROM promotions pr
	LEFT JOIN products p ON p.id = pr.product_id
	LEFT JOIN categories c ON c.id = pr.category_id`

func scanPromotion(sc interface{ Scan(...any) error }) (models.Promotion, error) {
	var (
		p                    models.Promotion
		price, bundlePrice   int64
		startsOn, endsOn     sql.NullString
		active               int
		createdAt, updatedAt string
	)
	err := sc.Scan(&p.ID, &p.Name, &p.Kind, &p.Scope,
		&p.ProductID, &p.ProductName, &p.CategoryID, &p.CategoryName,
		&price, &p.PercentBP, &p.BundleQty, &bundlePrice,
		&startsOn, &endsOn, &p.Priority, &active, &p.Notes,
		&createdAt, &updatedAt)
	if err != nil {
		return models.Promotion{}, err
	}
	p.Price = money.Amount(price)
	p.BundlePrice = money.Amount(bundlePrice)
	p.StartsOn = nullTime(startsOn)
	p.EndsOn = nullTime(endsOn)
	p.IsActive = active == 1
	p.CreatedAt = parseTime(createdAt)
	p.UpdatedAt = parseTime(updatedAt)
	return p, nil
}

// PromotionFilter narrows the promotions listing.
type PromotionFilter struct {
	// Status is "", "running", "scheduled", "ended", or "paused". The first
	// three are worked out from the dates rather than stored, so a promotion
	// starts and finishes on time without anything having to run overnight.
	Status     string
	ProductID  int64
	CategoryID int64
}

// Promotions lists offers for the backoffice, newest first.
func (s *Store) Promotions(ctx context.Context, f PromotionFilter) ([]models.Promotion, error) {
	var (
		clauses []string
		args    []any
	)
	if f.ProductID > 0 {
		clauses = append(clauses, "pr.product_id = ?")
		args = append(args, f.ProductID)
	}
	if f.CategoryID > 0 {
		clauses = append(clauses, "pr.category_id = ?")
		args = append(args, f.CategoryID)
	}
	q := promotionSelect
	if len(clauses) > 0 {
		q += " WHERE " + strings.Join(clauses, " AND ")
	}
	q += ` ORDER BY pr.is_active DESC, pr.id DESC`

	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, wrap("list promotions", err)
	}
	defer rows.Close()

	now := time.Now()
	var out []models.Promotion
	for rows.Next() {
		p, err := scanPromotion(rows)
		if err != nil {
			return nil, wrap("scan promotion", err)
		}
		if f.Status != "" && p.Status(now) != f.Status {
			continue
		}
		out = append(out, p)
	}
	return out, wrap("iterate promotions", rows.Err())
}

// Promotion loads one offer.
func (s *Store) Promotion(ctx context.Context, id int64) (models.Promotion, error) {
	row := s.db.QueryRowContext(ctx, promotionSelect+` WHERE pr.id = ?`, id)
	p, err := scanPromotion(row)
	return p, wrap("load promotion", err)
}

// LivePromotions returns every offer that should be pricing sales on a date.
//
// The date filtering is done in SQL so the till is not handed a season's worth
// of finished promotions to sift through on every scan.
func (s *Store) LivePromotions(ctx context.Context, on time.Time) ([]pricing.Promotion, error) {
	rows, err := s.db.QueryContext(ctx, promotionSelect+livePromotionWhere, livePromotionArgs(on)...)
	if err != nil {
		return nil, wrap("list live promotions", err)
	}
	defer rows.Close()
	return scanLivePromotions(rows)
}

// livePromotionsTx is LivePromotions inside an open transaction, so pricing a
// basket reads the same promotions the rest of the transaction will.
func livePromotionsTx(ctx context.Context, tx *sql.Tx, on time.Time) ([]pricing.Promotion, error) {
	rows, err := tx.QueryContext(ctx, promotionSelect+livePromotionWhere, livePromotionArgs(on)...)
	if err != nil {
		return nil, wrap("list live promotions", err)
	}
	defer rows.Close()
	return scanLivePromotions(rows)
}

// Dates are stored as plain yyyy-mm-dd, so a string comparison is a date
// comparison — and both ends are inclusive, because "ends 5 June" means the
// offer is still on when the shop shuts on the 5th.
const livePromotionWhere = `
	WHERE pr.is_active = 1
	  AND (pr.starts_on IS NULL OR pr.starts_on <= ?)
	  AND (pr.ends_on   IS NULL OR pr.ends_on   >= ?)`

func livePromotionArgs(on time.Time) []any {
	day := on.Format("2006-01-02")
	return []any{day, day}
}

func scanLivePromotions(rows *sql.Rows) ([]pricing.Promotion, error) {
	var out []pricing.Promotion
	for rows.Next() {
		p, err := scanPromotion(rows)
		if err != nil {
			return nil, wrap("scan live promotion", err)
		}
		out = append(out, p.Promotion)
	}
	return out, wrap("iterate live promotions", rows.Err())
}

// SavePromotion inserts or updates an offer and returns its ID.
func (s *Store) SavePromotion(ctx context.Context, p models.Promotion) (int64, error) {
	if err := validatePromotion(&p); err != nil {
		return 0, err
	}
	now := nowString()

	if p.ID == 0 {
		res, err := s.db.ExecContext(ctx, `
			INSERT INTO promotions (name, kind, scope, product_id, category_id, price_cents,
				percent_bp, bundle_qty, bundle_price_cents, starts_on, ends_on, priority,
				is_active, notes, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			p.Name, p.Kind, p.Scope, idArg(p.ProductID), idArg(p.CategoryID), int64(p.Price),
			p.PercentBP, p.BundleQty, int64(p.BundlePrice), dateArg(p.StartsOn), dateArg(p.EndsOn),
			p.Priority, boolInt(p.IsActive), p.Notes, now, now)
		if err != nil {
			return 0, wrap("create promotion", err)
		}
		id, _ := res.LastInsertId()
		return id, nil
	}

	_, err := s.db.ExecContext(ctx, `
		UPDATE promotions SET name = ?, kind = ?, scope = ?, product_id = ?, category_id = ?,
			price_cents = ?, percent_bp = ?, bundle_qty = ?, bundle_price_cents = ?,
			starts_on = ?, ends_on = ?, priority = ?, is_active = ?, notes = ?, updated_at = ?
		WHERE id = ?`,
		p.Name, p.Kind, p.Scope, idArg(p.ProductID), idArg(p.CategoryID), int64(p.Price),
		p.PercentBP, p.BundleQty, int64(p.BundlePrice), dateArg(p.StartsOn), dateArg(p.EndsOn),
		p.Priority, boolInt(p.IsActive), p.Notes, now, p.ID)
	return p.ID, wrap("update promotion", err)
}

// validatePromotion refuses the offers that would be meaningless or dangerous
// at the till, with a message the owner can act on.
func validatePromotion(p *models.Promotion) error {
	p.Name = strings.TrimSpace(p.Name)
	if p.Name == "" {
		return fmt.Errorf("save promotion: %w: give the promotion a name", ErrConflict)
	}

	switch p.Scope {
	case pricing.ScopeProduct:
		p.CategoryID = 0
		if p.ProductID == 0 {
			return fmt.Errorf("save promotion: %w: choose the product it applies to", ErrConflict)
		}
	case pricing.ScopeCategory:
		p.ProductID = 0
		if p.CategoryID == 0 {
			return fmt.Errorf("save promotion: %w: choose the category it applies to", ErrConflict)
		}
	default:
		return fmt.Errorf("save promotion: %w: choose what the promotion applies to", ErrConflict)
	}

	switch p.Kind {
	case pricing.SalePrice:
		if p.Price <= 0 {
			return fmt.Errorf("save promotion: %w: enter the sale price", ErrConflict)
		}
		p.PercentBP, p.BundleQty, p.BundlePrice = 0, 0, 0
	case pricing.PercentOff:
		if p.PercentBP <= 0 || p.PercentBP > 10000 {
			return fmt.Errorf("save promotion: %w: enter a discount between 0 and 100%%", ErrConflict)
		}
		p.Price, p.BundleQty, p.BundlePrice = 0, 0, 0
	case pricing.Bundle:
		if p.BundleQty < 2 {
			return fmt.Errorf("save promotion: %w: a multibuy needs a quantity of at least 2", ErrConflict)
		}
		if p.BundlePrice <= 0 {
			return fmt.Errorf("save promotion: %w: enter what the multibuy costs", ErrConflict)
		}
		p.Price, p.PercentBP = 0, 0
	default:
		return fmt.Errorf("save promotion: %w: choose a promotion type", ErrConflict)
	}

	if p.StartsOn != nil && p.EndsOn != nil && p.EndsOn.Before(*p.StartsOn) {
		return fmt.Errorf("save promotion: %w: the end date is before the start date", ErrConflict)
	}
	return nil
}

// SetPromotionActive pauses or resumes an offer without disturbing its dates,
// so a weekend deal can be stopped early and started again next week.
func (s *Store) SetPromotionActive(ctx context.Context, id int64, active bool) error {
	res, err := s.db.ExecContext(ctx,
		`UPDATE promotions SET is_active = ?, updated_at = ? WHERE id = ?`,
		boolInt(active), nowString(), id)
	if err != nil {
		return wrap("set promotion active", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("set promotion active: %w", ErrNotFound)
	}
	return nil
}

// DeletePromotion removes an offer.
//
// Sales that ran through it are unaffected: each line kept the price it was
// charged and the promotion's name as a snapshot, precisely so history does not
// depend on this row still being here.
func (s *Store) DeletePromotion(ctx context.Context, id int64) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM promotions WHERE id = ?`, id)
	return wrap("delete promotion", err)
}

// PromotionUsage reports how many sale lines an offer has priced, so the
// backoffice can show whether it is earning its keep.
func (s *Store) PromotionUsage(ctx context.Context, from, to time.Time) (map[int64]PromoUse, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT i.promotion_id, COUNT(*), SUM(i.qty),
		       SUM(CAST(ROUND(i.qty * i.list_price_cents) AS INTEGER) - (CAST(ROUND(i.qty * i.unit_price_cents) AS INTEGER) - i.discount_cents)),
		       SUM(i.total_cents)
		FROM sale_items i
		JOIN sales s ON s.id = i.sale_id
		WHERE i.promotion_id <> 0 AND s.created_at >= ? AND s.created_at < ?
		  AND s.status IN `+soldStatuses+`
		GROUP BY i.promotion_id`,
		formatTime(from), formatTime(to))
	if err != nil {
		return nil, wrap("promotion usage", err)
	}
	defer rows.Close()

	out := map[int64]PromoUse{}
	for rows.Next() {
		var (
			id             int64
			u              PromoUse
			given, revenue int64
		)
		if err := rows.Scan(&id, &u.Lines, &u.Qty, &given, &revenue); err != nil {
			return nil, wrap("scan promotion usage", err)
		}
		u.GivenAway = money.Amount(given)
		u.Revenue = money.Amount(revenue)
		out[id] = u
	}
	return out, wrap("iterate promotion usage", rows.Err())
}

// PromoUse is what one promotion did over a period.
type PromoUse struct {
	Lines     int
	Qty       float64
	GivenAway money.Amount
	Revenue   money.Amount
}

// decorateProducts hangs today's offers on a list of products, so every screen
// that shows a price shows the promoted one without asking a second question.
func decorateProducts(products []models.Product, promos []pricing.Promotion, on time.Time) {
	if len(promos) == 0 {
		return
	}
	for i := range products {
		p := &products[i]
		quote, promo, ok := pricing.Shelf(p.Price, p.ID, p.CategoryID, on, promos)
		if !ok {
			continue
		}
		p.ShelfPrice = quote.UnitPrice
		p.Promo = &models.Promotion{Promotion: promo}
	}
}

// withPricing decorates products with whatever is running today. Every product
// read that can reach a screen goes through it, so a promoted price can never
// be shown on one page and missed on another.
func (s *Store) withPricing(ctx context.Context, products []models.Product) ([]models.Product, error) {
	if len(products) == 0 {
		return products, nil
	}
	now := time.Now()
	promos, err := s.LivePromotions(ctx, now)
	if err != nil {
		return nil, err
	}
	decorateProducts(products, promos, now)
	return products, nil
}

// dateArg renders an optional calendar date for binding, storing NULL for none.
// Promotions are scheduled in whole local days, not instants, so they are
// stored as bare dates: a deal that ends "on Sunday" should not finish at some
// hour of Sunday that depends on where the server thinks it is.
func dateArg(t *time.Time) any {
	if t == nil || t.IsZero() {
		return nil
	}
	return t.Format("2006-01-02")
}

// ParseDate reads a yyyy-mm-dd form field into an optional local date.
func ParseDate(raw string) (*time.Time, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}
	t, err := time.ParseInLocation("2006-01-02", raw, time.Local)
	if err != nil {
		return nil, fmt.Errorf("read date %q: %w: use the date picker", raw, ErrConflict)
	}
	return &t, nil
}

// ParsePercent reads a percentage field into basis points.
func ParsePercent(raw string) (int64, error) {
	bp, err := money.ParseRate(raw)
	if err != nil {
		return 0, fmt.Errorf("read percentage %q: %w: enter a number between 0 and 100", raw, ErrConflict)
	}
	return bp, nil
}

// ParseQty reads a quantity field, refusing anything that is not a number.
func ParseQty(raw string) (float64, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0, nil
	}
	v, err := strconv.ParseFloat(raw, 64)
	if err != nil {
		return 0, fmt.Errorf("read quantity %q: %w: enter a number", raw, ErrConflict)
	}
	return v, nil
}
