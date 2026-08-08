package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/channyeintun/pos/internal/models"
	"github.com/channyeintun/pos/internal/money"
	"github.com/channyeintun/pos/internal/photo"
)

// --- categories -------------------------------------------------------------

// Categories lists product groups with their product counts.
func (s *Store) Categories(ctx context.Context, includeInactive bool) ([]models.Category, error) {
	q := `
		SELECT c.id, c.name, c.color, c.icon, c.sort_order, c.is_active,
		       (SELECT COUNT(*) FROM products p WHERE p.category_id = c.id AND p.is_active = 1)
		FROM categories c`
	if !includeInactive {
		q += ` WHERE c.is_active = 1`
	}
	q += ` ORDER BY c.sort_order, c.name`

	rows, err := s.db.QueryContext(ctx, q)
	if err != nil {
		return nil, wrap("list categories", err)
	}
	defer rows.Close()

	var out []models.Category
	for rows.Next() {
		var (
			c      models.Category
			active int
		)
		if err := rows.Scan(&c.ID, &c.Name, &c.Color, &c.Icon, &c.SortOrder, &active, &c.ProductCount); err != nil {
			return nil, wrap("scan category", err)
		}
		c.IsActive = active == 1
		out = append(out, c)
	}
	return out, wrap("iterate categories", rows.Err())
}

// Category loads one product group.
func (s *Store) Category(ctx context.Context, id int64) (models.Category, error) {
	var (
		c      models.Category
		active int
	)
	err := s.db.QueryRowContext(ctx,
		`SELECT id, name, color, icon, sort_order, is_active FROM categories WHERE id = ?`, id).
		Scan(&c.ID, &c.Name, &c.Color, &c.Icon, &c.SortOrder, &active)
	c.IsActive = active == 1
	return c, wrap("load category", err)
}

// SaveCategory inserts or updates a product group and returns its ID.
func (s *Store) SaveCategory(ctx context.Context, c models.Category) (int64, error) {
	if strings.TrimSpace(c.Name) == "" {
		return 0, fmt.Errorf("save category: %w: name is required", ErrConflict)
	}
	if c.ID == 0 {
		res, err := s.db.ExecContext(ctx,
			`INSERT INTO categories (name, color, icon, sort_order, is_active) VALUES (?, ?, ?, ?, ?)`,
			strings.TrimSpace(c.Name), c.Color, c.Icon, c.SortOrder, boolInt(c.IsActive))
		if err != nil {
			return 0, wrap("create category", err)
		}
		id, _ := res.LastInsertId()
		return id, nil
	}
	_, err := s.db.ExecContext(ctx,
		`UPDATE categories SET name = ?, color = ?, icon = ?, sort_order = ?, is_active = ? WHERE id = ?`,
		strings.TrimSpace(c.Name), c.Color, c.Icon, c.SortOrder, boolInt(c.IsActive), c.ID)
	return c.ID, wrap("update category", err)
}

// DeleteCategory removes a group; its products fall back to uncategorised.
func (s *Store) DeleteCategory(ctx context.Context, id int64) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM categories WHERE id = ?`, id)
	return wrap("delete category", err)
}

// --- suppliers --------------------------------------------------------------

// Suppliers lists vendors with the number of products sourced from each.
func (s *Store) Suppliers(ctx context.Context, includeInactive bool) ([]models.Supplier, error) {
	q := `
		SELECT s.id, s.name, s.contact, s.phone, s.email, s.address, s.notes, s.is_active, s.created_at,
		       (SELECT COUNT(*) FROM products p WHERE p.supplier_id = s.id AND p.is_active = 1)
		FROM suppliers s`
	if !includeInactive {
		q += ` WHERE s.is_active = 1`
	}
	q += ` ORDER BY s.name`

	rows, err := s.db.QueryContext(ctx, q)
	if err != nil {
		return nil, wrap("list suppliers", err)
	}
	defer rows.Close()

	var out []models.Supplier
	for rows.Next() {
		var (
			sup       models.Supplier
			active    int
			createdAt string
		)
		if err := rows.Scan(&sup.ID, &sup.Name, &sup.Contact, &sup.Phone, &sup.Email,
			&sup.Address, &sup.Notes, &active, &createdAt, &sup.ProductCount); err != nil {
			return nil, wrap("scan supplier", err)
		}
		sup.IsActive = active == 1
		sup.CreatedAt = parseTime(createdAt)
		out = append(out, sup)
	}
	return out, wrap("iterate suppliers", rows.Err())
}

// Supplier loads one vendor.
func (s *Store) Supplier(ctx context.Context, id int64) (models.Supplier, error) {
	var (
		sup       models.Supplier
		active    int
		createdAt string
	)
	err := s.db.QueryRowContext(ctx,
		`SELECT id, name, contact, phone, email, address, notes, is_active, created_at FROM suppliers WHERE id = ?`, id).
		Scan(&sup.ID, &sup.Name, &sup.Contact, &sup.Phone, &sup.Email, &sup.Address, &sup.Notes, &active, &createdAt)
	sup.IsActive = active == 1
	sup.CreatedAt = parseTime(createdAt)
	return sup, wrap("load supplier", err)
}

// SaveSupplier inserts or updates a vendor and returns its ID.
func (s *Store) SaveSupplier(ctx context.Context, sup models.Supplier) (int64, error) {
	if strings.TrimSpace(sup.Name) == "" {
		return 0, fmt.Errorf("save supplier: %w: name is required", ErrConflict)
	}
	if sup.ID == 0 {
		res, err := s.db.ExecContext(ctx, `
			INSERT INTO suppliers (name, contact, phone, email, address, notes, is_active, created_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
			strings.TrimSpace(sup.Name), sup.Contact, sup.Phone, sup.Email, sup.Address,
			sup.Notes, boolInt(sup.IsActive), nowString())
		if err != nil {
			return 0, wrap("create supplier", err)
		}
		id, _ := res.LastInsertId()
		return id, nil
	}
	_, err := s.db.ExecContext(ctx, `
		UPDATE suppliers SET name = ?, contact = ?, phone = ?, email = ?, address = ?, notes = ?, is_active = ?
		WHERE id = ?`,
		strings.TrimSpace(sup.Name), sup.Contact, sup.Phone, sup.Email, sup.Address,
		sup.Notes, boolInt(sup.IsActive), sup.ID)
	return sup.ID, wrap("update supplier", err)
}

// DeleteSupplier removes a vendor; its products keep working without one.
func (s *Store) DeleteSupplier(ctx context.Context, id int64) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM suppliers WHERE id = ?`, id)
	return wrap("delete supplier", err)
}

// --- tax rates --------------------------------------------------------------

// TaxRates lists configured sales-tax rates.
func (s *Store) TaxRates(ctx context.Context) ([]models.TaxRate, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, name, rate_bp, is_default FROM tax_rates ORDER BY is_default DESC, rate_bp, name`)
	if err != nil {
		return nil, wrap("list tax rates", err)
	}
	defer rows.Close()

	var out []models.TaxRate
	for rows.Next() {
		var (
			t   models.TaxRate
			def int
		)
		if err := rows.Scan(&t.ID, &t.Name, &t.RateBP, &def); err != nil {
			return nil, wrap("scan tax rate", err)
		}
		t.IsDefault = def == 1
		out = append(out, t)
	}
	return out, wrap("iterate tax rates", rows.Err())
}

// SaveTaxRate inserts or updates a tax rate, keeping at most one default.
func (s *Store) SaveTaxRate(ctx context.Context, t models.TaxRate) (int64, error) {
	if strings.TrimSpace(t.Name) == "" {
		return 0, fmt.Errorf("save tax rate: %w: name is required", ErrConflict)
	}
	var id int64
	err := s.db.Tx(ctx, func(tx *sql.Tx) error {
		if t.IsDefault {
			if _, err := tx.ExecContext(ctx, `UPDATE tax_rates SET is_default = 0`); err != nil {
				return err
			}
		}
		if t.ID == 0 {
			res, err := tx.ExecContext(ctx,
				`INSERT INTO tax_rates (name, rate_bp, is_default) VALUES (?, ?, ?)`,
				strings.TrimSpace(t.Name), t.RateBP, boolInt(t.IsDefault))
			if err != nil {
				return err
			}
			id, _ = res.LastInsertId()
			return nil
		}
		id = t.ID
		_, err := tx.ExecContext(ctx,
			`UPDATE tax_rates SET name = ?, rate_bp = ?, is_default = ? WHERE id = ?`,
			strings.TrimSpace(t.Name), t.RateBP, boolInt(t.IsDefault), t.ID)
		return err
	})
	return id, wrap("save tax rate", err)
}

// DeleteTaxRate removes a rate. Products using it fall back to no tax.
func (s *Store) DeleteTaxRate(ctx context.Context, id int64) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM tax_rates WHERE id = ?`, id)
	return wrap("delete tax rate", err)
}

// --- products ---------------------------------------------------------------

const productSelect = `
	SELECT p.id, p.sku, p.barcode, p.name,
	       COALESCE(p.category_id, 0), COALESCE(c.name, ''), COALESCE(c.color, '#64748b'),
	       COALESCE(p.supplier_id, 0), COALESCE(s.name, ''),
	       COALESCE(p.tax_rate_id, 0), COALESCE(t.rate_bp, 0), COALESCE(t.name, ''),
	       p.unit, p.cost_cents, p.price_cents, p.stock_qty, p.reorder_level, p.reorder_qty,
	       p.track_stock, p.is_open_price, p.is_age_restricted, p.min_age, p.is_favorite,
	       p.emoji, p.is_active, p.created_at, p.updated_at,
	       COALESCE(img.hash, '')
	FROM products p
	LEFT JOIN categories c ON c.id = p.category_id
	LEFT JOIN suppliers s ON s.id = p.supplier_id
	LEFT JOIN tax_rates t ON t.id = p.tax_rate_id
	-- Only the hash, never the bytes: this join rides along on every product
	-- query, and dragging image data through the register grid would be a
	-- pointless megabyte on every scan.
	LEFT JOIN product_images img ON img.product_id = p.id`

func scanProduct(sc interface{ Scan(...any) error }) (models.Product, error) {
	var (
		p                                                 models.Product
		track, openPrice, ageRestricted, favorite, active int
		createdAt, updatedAt                              string
		cost, price                                       int64
	)
	err := sc.Scan(&p.ID, &p.SKU, &p.Barcode, &p.Name,
		&p.CategoryID, &p.CategoryName, &p.CategoryColor,
		&p.SupplierID, &p.SupplierName,
		&p.TaxRateID, &p.TaxRateBP, &p.TaxRateName,
		&p.Unit, &cost, &price, &p.StockQty, &p.ReorderLevel, &p.ReorderQty,
		&track, &openPrice, &ageRestricted, &p.MinAge, &favorite,
		&p.Emoji, &active, &createdAt, &updatedAt, &p.ImageHash)
	if err != nil {
		return models.Product{}, err
	}
	p.Cost = money.Amount(cost)
	p.Price = money.Amount(price)
	p.TrackStock = track == 1
	p.IsOpenPrice = openPrice == 1
	p.IsAgeRestricted = ageRestricted == 1
	p.IsFavorite = favorite == 1
	p.IsActive = active == 1
	p.CreatedAt = parseTime(createdAt)
	p.UpdatedAt = parseTime(updatedAt)
	return p, nil
}

// ProductFilter narrows a product listing.
type ProductFilter struct {
	Search          string
	CategoryID      int64
	SupplierID      int64
	Stock           string // "", "low", "out", "in"
	IncludeInactive bool
	FavoritesOnly   bool
	Sort            string
	Limit           int
	Offset          int
}

// where builds the shared WHERE clause and its arguments.
func (f ProductFilter) where() (string, []any) {
	var (
		clauses []string
		args    []any
	)
	if !f.IncludeInactive {
		clauses = append(clauses, "p.is_active = 1")
	}
	if q := strings.TrimSpace(f.Search); q != "" {
		like := "%" + strings.ToLower(q) + "%"
		clauses = append(clauses, `(LOWER(p.name) LIKE ? OR LOWER(p.sku) LIKE ? OR p.barcode = ?
			OR EXISTS (SELECT 1 FROM product_barcodes b WHERE b.product_id = p.id AND b.barcode = ?))`)
		args = append(args, like, like, q, q)
	}
	if f.CategoryID > 0 {
		clauses = append(clauses, "p.category_id = ?")
		args = append(args, f.CategoryID)
	}
	if f.SupplierID > 0 {
		clauses = append(clauses, "p.supplier_id = ?")
		args = append(args, f.SupplierID)
	}
	if f.FavoritesOnly {
		clauses = append(clauses, "p.is_favorite = 1")
	}
	switch f.Stock {
	case "low":
		clauses = append(clauses, "p.track_stock = 1 AND p.reorder_level > 0 AND p.stock_qty <= p.reorder_level")
	case "out":
		clauses = append(clauses, "p.track_stock = 1 AND p.stock_qty <= 0")
	case "in":
		clauses = append(clauses, "(p.track_stock = 0 OR p.stock_qty > 0)")
	}
	if len(clauses) == 0 {
		return "", nil
	}
	return " WHERE " + strings.Join(clauses, " AND "), args
}

// orderBy maps a sort key to a safe SQL ordering.
func (f ProductFilter) orderBy() string {
	switch f.Sort {
	case "name_desc":
		return " ORDER BY p.name DESC"
	case "price":
		return " ORDER BY p.price_cents, p.name"
	case "price_desc":
		return " ORDER BY p.price_cents DESC, p.name"
	case "stock":
		// Untracked lines have no meaningful quantity, so they sort last
		// rather than crowding the top of a "what is running out" view.
		return " ORDER BY p.track_stock DESC, p.stock_qty, p.name"
	case "stock_desc":
		return " ORDER BY p.track_stock DESC, p.stock_qty DESC, p.name"
	case "margin":
		return " ORDER BY (p.price_cents - p.cost_cents) DESC, p.name"
	case "newest":
		return " ORDER BY p.id DESC"
	default:
		return " ORDER BY p.name"
	}
}

// Products lists products matching a filter.
func (s *Store) Products(ctx context.Context, f ProductFilter) ([]models.Product, error) {
	where, args := f.where()
	q := productSelect + where + f.orderBy()
	if f.Limit > 0 {
		q += " LIMIT " + strconv.Itoa(f.Limit)
		if f.Offset > 0 {
			q += " OFFSET " + strconv.Itoa(f.Offset)
		}
	}

	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, wrap("list products", err)
	}
	defer rows.Close()

	var out []models.Product
	for rows.Next() {
		p, err := scanProduct(rows)
		if err != nil {
			return nil, wrap("scan product", err)
		}
		out = append(out, p)
	}
	if err := rows.Err(); err != nil {
		return nil, wrap("iterate products", err)
	}
	return s.withPricing(ctx, out)
}

// CountProducts returns how many products match a filter, ignoring paging.
func (s *Store) CountProducts(ctx context.Context, f ProductFilter) (int, error) {
	where, args := f.where()
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM products p`+where, args...).Scan(&n)
	return n, wrap("count products", err)
}

// Product loads one product by ID, with whatever offer is running on it today.
func (s *Store) Product(ctx context.Context, id int64) (models.Product, error) {
	row := s.db.QueryRowContext(ctx, productSelect+` WHERE p.id = ?`, id)
	p, err := scanProduct(row)
	if err != nil {
		return models.Product{}, wrap("load product", err)
	}
	priced, err := s.withPricing(ctx, []models.Product{p})
	if err != nil {
		return models.Product{}, err
	}
	return priced[0], nil
}

// ProductByBarcode resolves a scanned code, checking the primary barcode, the
// extra pack barcodes, and finally the SKU. The returned multiplier is how
// many units that code represents (a 6-pack barcode returns 6).
func (s *Store) ProductByBarcode(ctx context.Context, code string) (models.Product, float64, error) {
	code = strings.TrimSpace(code)
	if code == "" {
		return models.Product{}, 0, fmt.Errorf("lookup barcode: %w", ErrNotFound)
	}

	row := s.db.QueryRowContext(ctx, productSelect+` WHERE p.barcode = ? AND p.is_active = 1 LIMIT 1`, code)
	if p, err := scanProduct(row); err == nil {
		priced, err := s.withPricing(ctx, []models.Product{p})
		if err != nil {
			return models.Product{}, 0, err
		}
		return priced[0], 1, nil
	}

	var (
		productID int64
		qty       float64
	)
	err := s.db.QueryRowContext(ctx,
		`SELECT product_id, qty FROM product_barcodes WHERE barcode = ? LIMIT 1`, code).Scan(&productID, &qty)
	if err == nil {
		p, err := s.Product(ctx, productID)
		if err != nil {
			return models.Product{}, 0, err
		}
		if qty <= 0 {
			qty = 1
		}
		return p, qty, nil
	}

	row = s.db.QueryRowContext(ctx,
		productSelect+` WHERE LOWER(p.sku) = LOWER(?) AND p.is_active = 1 LIMIT 1`, code)
	p, err := scanProduct(row)
	if err != nil {
		return models.Product{}, 0, fmt.Errorf("lookup barcode %q: %w", code, ErrNotFound)
	}
	priced, err := s.withPricing(ctx, []models.Product{p})
	if err != nil {
		return models.Product{}, 0, err
	}
	return priced[0], 1, nil
}

// SaveProduct inserts or updates a product and returns its ID. Stock is not
// touched here; it only moves through the inventory ledger.
func (s *Store) SaveProduct(ctx context.Context, p models.Product) (int64, error) {
	if strings.TrimSpace(p.Name) == "" {
		return 0, fmt.Errorf("save product: %w: name is required", ErrConflict)
	}
	if strings.TrimSpace(p.SKU) == "" {
		return 0, fmt.Errorf("save product: %w: SKU is required", ErrConflict)
	}
	if p.Price < 0 || p.Cost < 0 {
		return 0, fmt.Errorf("save product: %w: prices cannot be negative", ErrConflict)
	}
	name := strings.TrimSpace(p.Name)
	sku := strings.ToUpper(strings.TrimSpace(p.SKU))
	barcode := strings.TrimSpace(p.Barcode)
	now := nowString()

	if p.ID == 0 {
		res, err := s.db.ExecContext(ctx, `
			INSERT INTO products (sku, barcode, name, category_id, supplier_id, tax_rate_id, unit,
				cost_cents, price_cents, stock_qty, reorder_level, reorder_qty, track_stock,
				is_open_price, is_age_restricted, min_age, is_favorite, emoji, is_active, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, 0, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			sku, barcode, name, idArg(p.CategoryID), idArg(p.SupplierID), idArg(p.TaxRateID), p.Unit,
			int64(p.Cost), int64(p.Price), p.ReorderLevel, p.ReorderQty, boolInt(p.TrackStock),
			boolInt(p.IsOpenPrice), boolInt(p.IsAgeRestricted), p.MinAge, boolInt(p.IsFavorite),
			p.Emoji, boolInt(p.IsActive), now, now)
		if err != nil {
			return 0, wrap("create product", err)
		}
		id, _ := res.LastInsertId()
		return id, nil
	}

	_, err := s.db.ExecContext(ctx, `
		UPDATE products SET sku = ?, barcode = ?, name = ?, category_id = ?, supplier_id = ?,
			tax_rate_id = ?, unit = ?, cost_cents = ?, price_cents = ?, reorder_level = ?, reorder_qty = ?,
			track_stock = ?, is_open_price = ?, is_age_restricted = ?, min_age = ?, is_favorite = ?,
			emoji = ?, is_active = ?, updated_at = ?
		WHERE id = ?`,
		sku, barcode, name, idArg(p.CategoryID), idArg(p.SupplierID), idArg(p.TaxRateID), p.Unit,
		int64(p.Cost), int64(p.Price), p.ReorderLevel, p.ReorderQty, boolInt(p.TrackStock),
		boolInt(p.IsOpenPrice), boolInt(p.IsAgeRestricted), p.MinAge, boolInt(p.IsFavorite),
		p.Emoji, boolInt(p.IsActive), now, p.ID)
	return p.ID, wrap("update product", err)
}

// SetProductActive archives or restores a product. Products are never deleted
// once they appear on a sale, so history stays intact.
func (s *Store) SetProductActive(ctx context.Context, id int64, active bool) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE products SET is_active = ?, updated_at = ? WHERE id = ?`, boolInt(active), nowString(), id)
	return wrap("set product active", err)
}

// ToggleFavorite flips whether a product appears on the register quick grid.
func (s *Store) ToggleFavorite(ctx context.Context, id int64) (bool, error) {
	var fav int
	err := s.db.QueryRowContext(ctx,
		`UPDATE products SET is_favorite = 1 - is_favorite, updated_at = ? WHERE id = ? RETURNING is_favorite`,
		nowString(), id).Scan(&fav)
	return fav == 1, wrap("toggle favorite", err)
}

// DeleteProduct removes a product that has never been sold. Products with
// history are archived instead.
func (s *Store) DeleteProduct(ctx context.Context, id int64) error {
	var used int
	if err := s.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM sale_items WHERE product_id = ?`, id).Scan(&used); err != nil {
		return wrap("check product usage", err)
	}
	if used > 0 {
		return fmt.Errorf("delete product: %w: this product appears on %d sale lines, archive it instead", ErrConflict, used)
	}
	_, err := s.db.ExecContext(ctx, `DELETE FROM products WHERE id = ?`, id)
	return wrap("delete product", err)
}

// ProductBarcodes lists the extra pack barcodes for a product.
func (s *Store) ProductBarcodes(ctx context.Context, productID int64) ([]ProductBarcode, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, product_id, barcode, qty, label FROM product_barcodes WHERE product_id = ? ORDER BY qty`, productID)
	if err != nil {
		return nil, wrap("list product barcodes", err)
	}
	defer rows.Close()

	var out []ProductBarcode
	for rows.Next() {
		var b ProductBarcode
		if err := rows.Scan(&b.ID, &b.ProductID, &b.Barcode, &b.Qty, &b.Label); err != nil {
			return nil, wrap("scan product barcode", err)
		}
		out = append(out, b)
	}
	return out, wrap("iterate product barcodes", rows.Err())
}

// ProductBarcode is an alternate code that maps to a multi-unit pack.
type ProductBarcode struct {
	ID        int64
	ProductID int64
	Barcode   string
	Qty       float64
	Label     string
}

// AddProductBarcode registers an alternate barcode for a product.
func (s *Store) AddProductBarcode(ctx context.Context, b ProductBarcode) error {
	if strings.TrimSpace(b.Barcode) == "" {
		return fmt.Errorf("add barcode: %w: barcode is required", ErrConflict)
	}
	if b.Qty <= 0 {
		b.Qty = 1
	}
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO product_barcodes (product_id, barcode, qty, label) VALUES (?, ?, ?, ?)`,
		b.ProductID, strings.TrimSpace(b.Barcode), b.Qty, b.Label)
	return wrap("add barcode", err)
}

// DeleteProductBarcode removes an alternate barcode.
func (s *Store) DeleteProductBarcode(ctx context.Context, id int64) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM product_barcodes WHERE id = ?`, id)
	return wrap("delete barcode", err)
}

// NextSKU suggests an unused SKU so the new-product form is one click faster.
func (s *Store) NextSKU(ctx context.Context) string {
	var max sql.NullInt64
	err := s.db.QueryRowContext(ctx,
		`SELECT MAX(CAST(SUBSTR(sku, 5) AS INTEGER)) FROM products WHERE sku LIKE 'SKU-%'`).Scan(&max)
	if err != nil {
		return "SKU-1001"
	}
	next := nullInt(max) + 1
	if next < 1001 {
		next = 1001
	}
	return "SKU-" + strconv.FormatInt(next, 10)
}

// --- product images ----------------------------------------------------------

// ProductImage is one stored rendition, ready to write to a response.
type ProductImage struct {
	Bytes     []byte
	Hash      string
	UpdatedAt time.Time
}

// SetProductImage replaces a product's photograph.
//
// It takes already-processed renditions rather than an upload: turning bytes
// into an image is the photo package's job, and keeping that out of here means
// the store never holds anything a client sent.
func (s *Store) SetProductImage(ctx context.Context, productID int64, r photo.Rendition) error {
	if productID == 0 {
		return fmt.Errorf("set product image: no product")
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO product_images
		    (product_id, thumb, large, width, height, byte_size, hash, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (product_id) DO UPDATE SET
		    thumb = excluded.thumb, large = excluded.large,
		    width = excluded.width, height = excluded.height,
		    byte_size = excluded.byte_size, hash = excluded.hash,
		    updated_at = excluded.updated_at`,
		productID, r.Thumb, r.Full, r.Width, r.Height, r.Bytes(), r.Hash, nowString())
	return wrap("set product image", err)
}

// ProductImage returns one rendition. Pass thumb=true for the small one.
func (s *Store) ProductImage(ctx context.Context, productID int64, thumb bool) (ProductImage, error) {
	column := "large"
	if thumb {
		column = "thumb"
	}
	var (
		img       ProductImage
		updatedAt string
	)
	// The column name is chosen from a two-value switch above, never from input.
	err := s.db.QueryRowContext(ctx,
		`SELECT `+column+`, hash, updated_at FROM product_images WHERE product_id = ?`,
		productID).Scan(&img.Bytes, &img.Hash, &updatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return ProductImage{}, ErrNotFound
	}
	if err != nil {
		return ProductImage{}, wrap("load product image", err)
	}
	img.UpdatedAt, _ = time.Parse(time.RFC3339, updatedAt)
	return img, nil
}

// DeleteProductImage removes a product's photograph.
func (s *Store) DeleteProductImage(ctx context.Context, productID int64) error {
	_, err := s.db.ExecContext(ctx,
		`DELETE FROM product_images WHERE product_id = ?`, productID)
	return wrap("delete product image", err)
}

// ProductImageUsage reports how many photographs are stored and how much space
// they take, for the settings page.
func (s *Store) ProductImageUsage(ctx context.Context) (count int, bytes int64, err error) {
	err = s.db.QueryRowContext(ctx,
		`SELECT COUNT(*), COALESCE(SUM(byte_size), 0) FROM product_images`).
		Scan(&count, &bytes)
	if err != nil {
		return 0, 0, wrap("product image usage", err)
	}
	return count, bytes, nil
}
