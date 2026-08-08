package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/channyeintun/pos/internal/models"
	"github.com/channyeintun/pos/internal/money"
	"github.com/channyeintun/pos/internal/pricing"
)

// A cart is a sale row with status 'held'. The one with an empty hold_label is
// the cashier's active basket; the rest are parked transactions they can recall.
// Keeping the cart in the database means a browser refresh, a crash, or a
// second tab never loses a customer's basket.

const saleSelect = `
	SELECT s.id, s.receipt_no, COALESCE(s.shift_id, 0), s.user_id, COALESCE(u.name, ''),
	       COALESCE(s.customer_id, 0), COALESCE(c.name, ''), s.status,
	       s.subtotal_cents, s.discount_cents, s.tax_cents, s.total_cents, s.cost_cents,
	       s.paid_cents, s.change_cents, s.refunded_cents, s.note, s.hold_label,
	       s.created_at, s.completed_at, s.voided_at, COALESCE(s.voided_by, 0), s.void_reason
	FROM sales s
	LEFT JOIN users u ON u.id = s.user_id
	LEFT JOIN customers c ON c.id = s.customer_id`

func scanSale(sc interface{ Scan(...any) error }) (models.Sale, error) {
	var (
		s                                                            models.Sale
		subtotal, discount, tax, total, cost, paid, change, refunded int64
		createdAt                                                    string
		completedAt, voidedAt                                        sql.NullString
	)
	err := sc.Scan(&s.ID, &s.ReceiptNo, &s.ShiftID, &s.UserID, &s.UserName,
		&s.CustomerID, &s.CustomerNam, &s.Status,
		&subtotal, &discount, &tax, &total, &cost, &paid, &change, &refunded,
		&s.Note, &s.HoldLabel, &createdAt, &completedAt, &voidedAt, &s.VoidedBy, &s.VoidReason)
	if err != nil {
		return models.Sale{}, err
	}
	s.Subtotal = money.Amount(subtotal)
	s.Discount = money.Amount(discount)
	s.Tax = money.Amount(tax)
	s.Total = money.Amount(total)
	s.Cost = money.Amount(cost)
	s.Paid = money.Amount(paid)
	s.Change = money.Amount(change)
	s.Refunded = money.Amount(refunded)
	s.CreatedAt = parseTime(createdAt)
	s.CompletedAt = nullTime(completedAt)
	s.VoidedAt = nullTime(voidedAt)
	return s, nil
}

// --- cart lifecycle ---------------------------------------------------------

// CurrentCart returns the cashier's active basket, creating one if needed.
func (s *Store) CurrentCart(ctx context.Context, userID int64) (models.Sale, error) {
	row := s.db.QueryRowContext(ctx,
		saleSelect+` WHERE s.user_id = ? AND s.status = 'held' AND s.hold_label = '' ORDER BY s.id DESC LIMIT 1`, userID)
	sale, err := scanSale(row)
	if err == nil {
		return s.withSaleDetail(ctx, sale)
	}

	res, err := s.db.ExecContext(ctx, `
		INSERT INTO sales (receipt_no, user_id, status, created_at) VALUES (?, ?, 'held', ?)`,
		tempReceiptNo(), userID, nowString())
	if err != nil {
		return models.Sale{}, wrap("create cart", err)
	}
	id, _ := res.LastInsertId()
	return s.Sale(ctx, id)
}

// tempReceiptNo is a placeholder that keeps the unique index happy until the
// sale is completed and gets a real, sequential number.
func tempReceiptNo() string {
	b := make([]byte, 6)
	rand.Read(b)
	return "TMP-" + hex.EncodeToString(b)
}

// Sale loads one sale with its lines and payments.
func (s *Store) Sale(ctx context.Context, id int64) (models.Sale, error) {
	row := s.db.QueryRowContext(ctx, saleSelect+` WHERE s.id = ?`, id)
	sale, err := scanSale(row)
	if err != nil {
		return models.Sale{}, wrap("load sale", err)
	}
	return s.withSaleDetail(ctx, sale)
}

// SaleByReceipt looks a sale up by its printed receipt number.
func (s *Store) SaleByReceipt(ctx context.Context, receiptNo string) (models.Sale, error) {
	row := s.db.QueryRowContext(ctx,
		saleSelect+` WHERE UPPER(s.receipt_no) = UPPER(?)`, strings.TrimSpace(receiptNo))
	sale, err := scanSale(row)
	if err != nil {
		return models.Sale{}, wrap("load sale by receipt", err)
	}
	return s.withSaleDetail(ctx, sale)
}

func (s *Store) withSaleDetail(ctx context.Context, sale models.Sale) (models.Sale, error) {
	items, err := s.saleItems(ctx, sale.ID)
	if err != nil {
		return models.Sale{}, err
	}
	sale.Items = items

	rows, err := s.db.QueryContext(ctx,
		`SELECT id, sale_id, method, amount_cents, reference, created_at FROM payments WHERE sale_id = ? ORDER BY id`, sale.ID)
	if err != nil {
		return models.Sale{}, wrap("list payments", err)
	}
	defer rows.Close()
	for rows.Next() {
		var (
			p         models.Payment
			amount    int64
			createdAt string
		)
		if err := rows.Scan(&p.ID, &p.SaleID, &p.Method, &amount, &p.Reference, &createdAt); err != nil {
			return models.Sale{}, wrap("scan payment", err)
		}
		p.Amount = money.Amount(amount)
		p.CreatedAt = parseTime(createdAt)
		sale.Payments = append(sale.Payments, p)
	}
	return sale, wrap("iterate payments", rows.Err())
}

func (s *Store) saleItems(ctx context.Context, saleID int64) ([]models.SaleItem, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, sale_id, COALESCE(product_id, 0), name, sku, qty, refunded_qty,
		       unit_price_cents, list_price_cents, unit_cost_cents, discount_cents,
		       tax_rate_bp, tax_cents, total_cents, position,
		       promotion_id, promotion_label, pricing_mode
		FROM sale_items WHERE sale_id = ? ORDER BY position, id`, saleID)
	if err != nil {
		return nil, wrap("list sale items", err)
	}
	defer rows.Close()

	var out []models.SaleItem
	for rows.Next() {
		var (
			it                                      models.SaleItem
			price, list, cost, discount, tax, total int64
		)
		if err := rows.Scan(&it.ID, &it.SaleID, &it.ProductID, &it.Name, &it.SKU, &it.Qty, &it.RefundedQty,
			&price, &list, &cost, &discount, &it.TaxRateBP, &tax, &total, &it.Position,
			&it.PromotionID, &it.PromoLabel, &it.PricingMode); err != nil {
			return nil, wrap("scan sale item", err)
		}
		it.UnitPrice = money.Amount(price)
		it.ListPrice = money.Amount(list)
		it.UnitCost = money.Amount(cost)
		it.Discount = money.Amount(discount)
		it.Tax = money.Amount(tax)
		it.Total = money.Amount(total)
		out = append(out, it)
	}
	return out, wrap("iterate sale items", rows.Err())
}

// --- cart edits -------------------------------------------------------------

// AddToCart adds a product to the basket, merging with the existing line for
// the same product so scanning an item three times shows "x3" rather than three
// rows. Merging is not only tidier: a "2 for 5.00" can only be spotted on a
// line that knows it holds two.
//
// A price typed in by the cashier — an open-price key, a manager's override —
// starts a line of its own and is left alone by the pricing rules from then on.
func (s *Store) AddToCart(ctx context.Context, cartID, productID int64, qty float64, priceOverride *money.Amount) error {
	if qty == 0 {
		qty = 1
	}
	product, err := s.Product(ctx, productID)
	if err != nil {
		return err
	}
	if product.IsOpenPrice && priceOverride == nil {
		return fmt.Errorf("add to cart: %w: %s needs a price", ErrConflict, product.Name)
	}

	return s.db.Tx(ctx, func(tx *sql.Tx) error {
		if err := requireHeld(ctx, tx, cartID); err != nil {
			return err
		}

		if priceOverride != nil {
			if err := insertCartLine(ctx, tx, cartID, product, qty, *priceOverride, models.PricingManual); err != nil {
				return err
			}
			return s.recalc(ctx, tx, cartID)
		}

		var (
			existingID int64
			existQty   float64
		)
		err := tx.QueryRowContext(ctx, `
			SELECT id, qty FROM sale_items
			WHERE sale_id = ? AND product_id = ? AND pricing_mode = 'auto'
			ORDER BY id DESC LIMIT 1`, cartID, productID).Scan(&existingID, &existQty)
		switch {
		case err == nil:
			if _, err := tx.ExecContext(ctx,
				`UPDATE sale_items SET qty = ? WHERE id = ?`, existQty+qty, existingID); err != nil {
				return wrap("merge cart line", err)
			}
		case err == sql.ErrNoRows:
			if err := insertCartLine(ctx, tx, cartID, product, qty, product.Price, models.PricingAuto); err != nil {
				return err
			}
		default:
			return wrap("find cart line", err)
		}

		if err := s.repriceCart(ctx, tx, cartID); err != nil {
			return err
		}
		return s.recalc(ctx, tx, cartID)
	})
}

// insertCartLine appends a line at the end of the basket.
func insertCartLine(ctx context.Context, tx *sql.Tx, cartID int64, product models.Product, qty float64, price money.Amount, mode string) error {
	var position int
	tx.QueryRowContext(ctx,
		`SELECT COALESCE(MAX(position), 0) + 1 FROM sale_items WHERE sale_id = ?`, cartID).Scan(&position)

	// The list price on a hand-priced line is the price that was typed: nobody
	// saved anything, so a receipt must not claim they did.
	list := product.Price
	if mode == models.PricingManual {
		list = price
	}
	_, err := tx.ExecContext(ctx, `
		INSERT INTO sale_items (sale_id, product_id, name, sku, qty, unit_price_cents,
			list_price_cents, unit_cost_cents, tax_rate_bp, position, pricing_mode)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		cartID, product.ID, product.Name, product.SKU, qty, int64(price),
		int64(list), int64(product.Cost), product.TaxRateBP, position, mode)
	return wrap("add cart line", err)
}

// repriceCart re-prices every automatic line in a basket against the offers
// running today.
//
// It runs after any change that could alter the answer — a line added, a
// quantity nudged — and once more at checkout, so a basket parked over the end
// of a promotion is charged at the price that is valid when it is finally paid
// for, not the one it was quoted hours earlier. Hand-priced lines are skipped:
// the rules never overrule a person.
func (s *Store) repriceCart(ctx context.Context, tx *sql.Tx, cartID int64) error {
	type line struct {
		id         int64
		productID  int64
		categoryID int64
		qty        float64
		list       money.Amount
	}

	rows, err := tx.QueryContext(ctx, `
		SELECT i.id, i.product_id, COALESCE(p.category_id, 0), i.qty, p.price_cents
		FROM sale_items i
		JOIN products p ON p.id = i.product_id
		WHERE i.sale_id = ? AND i.pricing_mode = 'auto'`, cartID)
	if err != nil {
		return wrap("load lines to price", err)
	}
	var lines []line
	for rows.Next() {
		var (
			l    line
			list int64
		)
		if err := rows.Scan(&l.id, &l.productID, &l.categoryID, &l.qty, &list); err != nil {
			rows.Close()
			return wrap("scan line to price", err)
		}
		l.list = money.Amount(list)
		lines = append(lines, l)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return wrap("iterate lines to price", err)
	}
	if len(lines) == 0 {
		return nil
	}

	now := time.Now()
	promos, err := livePromotionsTx(ctx, tx, now)
	if err != nil {
		return err
	}

	for _, l := range lines {
		q := pricing.Apply(l.list, l.qty, l.productID, l.categoryID, now, promos)
		if _, err := tx.ExecContext(ctx, `
			UPDATE sale_items
			SET unit_price_cents = ?, list_price_cents = ?, discount_cents = ?,
			    promotion_id = ?, promotion_label = ?
			WHERE id = ?`,
			int64(q.UnitPrice), int64(q.ListPrice), int64(q.Discount),
			q.PromotionID, q.Label, l.id); err != nil {
			return wrap("apply promotion to line", err)
		}
	}
	return nil
}

// SetCartLineQty changes a line quantity, removing the line at zero.
func (s *Store) SetCartLineQty(ctx context.Context, cartID, itemID int64, qty float64) error {
	return s.db.Tx(ctx, func(tx *sql.Tx) error {
		if err := requireHeld(ctx, tx, cartID); err != nil {
			return err
		}
		if qty <= 0 {
			if _, err := tx.ExecContext(ctx, `DELETE FROM sale_items WHERE id = ? AND sale_id = ?`, itemID, cartID); err != nil {
				return wrap("remove cart line", err)
			}
		} else {
			if _, err := tx.ExecContext(ctx, `UPDATE sale_items SET qty = ? WHERE id = ? AND sale_id = ?`,
				qty, itemID, cartID); err != nil {
				return wrap("update cart line qty", err)
			}
		}
		// A quantity change can win or lose a multibuy, so the line is priced
		// again rather than keeping whatever it was quoted at one unit ago.
		if err := s.repriceCart(ctx, tx, cartID); err != nil {
			return err
		}
		return s.recalc(ctx, tx, cartID)
	})
}

// SetCartLinePrice overrides the unit price on a line (open-price items,
// manager price changes).
//
// Doing so takes the line out of the pricing rules for good: the promotion, if
// there was one, is cleared, and nothing will quietly put it back. Whoever
// typed the price is looking at the customer, and they win.
func (s *Store) SetCartLinePrice(ctx context.Context, cartID, itemID int64, price money.Amount) error {
	if price < 0 {
		return fmt.Errorf("set price: %w: price cannot be negative", ErrConflict)
	}
	return s.db.Tx(ctx, func(tx *sql.Tx) error {
		if err := requireHeld(ctx, tx, cartID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `
			UPDATE sale_items
			SET unit_price_cents = ?, list_price_cents = ?, discount_cents = 0,
			    promotion_id = 0, promotion_label = '', pricing_mode = 'manual'
			WHERE id = ? AND sale_id = ?`,
			int64(price), int64(price), itemID, cartID); err != nil {
			return wrap("set line price", err)
		}
		return s.recalc(ctx, tx, cartID)
	})
}

// SetCartLineDiscount sets a per-line discount amount.
//
// Like a price override this replaces the promotion rather than adding to it,
// so the receipt never shows two reductions the cashier did not intend and the
// customer cannot be charged an amount nobody can reconstruct.
func (s *Store) SetCartLineDiscount(ctx context.Context, cartID, itemID int64, discount money.Amount) error {
	if discount < 0 {
		return fmt.Errorf("set discount: %w: discount cannot be negative", ErrConflict)
	}
	return s.db.Tx(ctx, func(tx *sql.Tx) error {
		if err := requireHeld(ctx, tx, cartID); err != nil {
			return err
		}
		var (
			qty  float64
			list int64
		)
		// The discount is measured against the shelf price, not the promoted
		// one: "10% off" typed at the counter means 10% off the ticket price.
		if err := tx.QueryRowContext(ctx,
			`SELECT qty, CASE WHEN list_price_cents > 0 THEN list_price_cents ELSE unit_price_cents END
			 FROM sale_items WHERE id = ? AND sale_id = ?`,
			itemID, cartID).Scan(&qty, &list); err != nil {
			return wrap("load line total", err)
		}
		gross := money.Amount(list).Mul(qty)
		if discount > gross {
			return fmt.Errorf("set discount: %w: discount is larger than the line total", ErrConflict)
		}

		if discount == 0 {
			// Clearing the discount hands the line back to the pricing rules,
			// so a cashier who takes one off by mistake gets the shop's own
			// offer back rather than losing it for the rest of the sale.
			if _, err := tx.ExecContext(ctx, `
				UPDATE sale_items SET discount_cents = 0, pricing_mode = 'auto'
				WHERE id = ? AND sale_id = ?`, itemID, cartID); err != nil {
				return wrap("clear line discount", err)
			}
			if err := s.repriceCart(ctx, tx, cartID); err != nil {
				return err
			}
			return s.recalc(ctx, tx, cartID)
		}

		if _, err := tx.ExecContext(ctx, `
			UPDATE sale_items
			SET unit_price_cents = ?, discount_cents = ?,
			    promotion_id = 0, promotion_label = '', pricing_mode = 'manual'
			WHERE id = ? AND sale_id = ?`,
			list, int64(discount), itemID, cartID); err != nil {
			return wrap("set line discount", err)
		}
		return s.recalc(ctx, tx, cartID)
	})
}

// SetCartDiscount sets a whole-basket discount.
func (s *Store) SetCartDiscount(ctx context.Context, cartID int64, discount money.Amount) error {
	if discount < 0 {
		return fmt.Errorf("set discount: %w: discount cannot be negative", ErrConflict)
	}
	return s.db.Tx(ctx, func(tx *sql.Tx) error {
		if err := requireHeld(ctx, tx, cartID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx,
			`UPDATE sales SET basket_discount_cents = ? WHERE id = ?`, int64(discount), cartID); err != nil {
			return wrap("set cart discount", err)
		}
		return s.recalc(ctx, tx, cartID)
	})
}

// SetCartCustomer attaches or clears the loyalty customer on a basket.
func (s *Store) SetCartCustomer(ctx context.Context, cartID, customerID int64) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE sales SET customer_id = ? WHERE id = ? AND status = 'held'`, idArg(customerID), cartID)
	return wrap("set cart customer", err)
}

// SetCartNote stores a free-text note against the basket.
func (s *Store) SetCartNote(ctx context.Context, cartID int64, note string) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE sales SET note = ? WHERE id = ? AND status = 'held'`, note, cartID)
	return wrap("set cart note", err)
}

// ClearCart empties a basket without discarding the row.
func (s *Store) ClearCart(ctx context.Context, cartID int64) error {
	return s.db.Tx(ctx, func(tx *sql.Tx) error {
		if err := requireHeld(ctx, tx, cartID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM sale_items WHERE sale_id = ?`, cartID); err != nil {
			return wrap("clear cart", err)
		}
		if _, err := tx.ExecContext(ctx, `
			UPDATE sales SET discount_cents = 0, basket_discount_cents = 0,
				customer_id = NULL, note = '' WHERE id = ?`, cartID); err != nil {
			return wrap("reset cart", err)
		}
		return s.recalc(ctx, tx, cartID)
	})
}

// requireHeld guards cart edits so a completed sale can never be mutated.
func requireHeld(ctx context.Context, tx *sql.Tx, cartID int64) error {
	var status string
	if err := tx.QueryRowContext(ctx, `SELECT status FROM sales WHERE id = ?`, cartID).Scan(&status); err != nil {
		return wrap("load cart", err)
	}
	if status != models.SaleHeld {
		return fmt.Errorf("edit cart: %w: this sale is already %s", ErrConflict, status)
	}
	return nil
}

// --- totals -----------------------------------------------------------------

// recalc recomputes every derived amount on a sale from its lines. It is the
// single source of truth for pricing, so a rounding rule only ever exists here.
//
// A basket-level discount is spread across the lines in proportion to their
// value, with the last line absorbing the rounding remainder, so the line
// totals always add up to the basket total exactly.
func (s *Store) recalc(ctx context.Context, tx *sql.Tx, saleID int64) error {
	settings, err := s.Settings(ctx)
	if err != nil {
		return err
	}

	type line struct {
		id       int64
		qty      float64
		price    money.Amount
		cost     money.Amount
		discount money.Amount
		rateBP   int64
		gross    money.Amount // qty * price
		net      money.Amount // gross - line discount
	}

	rows, err := tx.QueryContext(ctx, `
		SELECT id, qty, unit_price_cents, unit_cost_cents, discount_cents, tax_rate_bp
		FROM sale_items WHERE sale_id = ? ORDER BY position, id`, saleID)
	if err != nil {
		return wrap("load lines for totals", err)
	}
	var lines []line
	for rows.Next() {
		var (
			l                     line
			price, cost, discount int64
		)
		if err := rows.Scan(&l.id, &l.qty, &price, &cost, &discount, &l.rateBP); err != nil {
			rows.Close()
			return wrap("scan line for totals", err)
		}
		l.price = money.Amount(price)
		l.cost = money.Amount(cost)
		l.discount = money.Amount(discount)
		l.gross = l.price.Mul(l.qty)
		l.net = l.gross - l.discount
		if l.net < 0 {
			l.net = 0
		}
		lines = append(lines, l)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return wrap("iterate lines for totals", err)
	}

	// The basket discount is read from its own column, never from
	// discount_cents. That column is this function's output — the line
	// discounts and the basket one added together — and reading it back as an
	// input would take the line discounts off a second time every time anything
	// on the sale changed.
	var cartDiscount int64
	if err := tx.QueryRowContext(ctx,
		`SELECT basket_discount_cents FROM sales WHERE id = ?`, saleID).Scan(&cartDiscount); err != nil {
		return wrap("load cart discount", err)
	}

	var sumNet money.Amount
	for _, l := range lines {
		sumNet += l.net
	}
	basket := money.Amount(cartDiscount)
	if basket > sumNet {
		basket = sumNet
	}

	var (
		subtotal   money.Amount // sum of gross line amounts, as displayed
		lineDisc   money.Amount
		totalTax   money.Amount
		totalCost  money.Amount
		lineTotals money.Amount
		allocated  money.Amount
	)

	for i, l := range lines {
		subtotal += l.gross
		lineDisc += l.discount
		totalCost += l.cost.Mul(l.qty)

		share := money.Zero
		if basket > 0 && sumNet > 0 {
			if i == len(lines)-1 {
				share = basket - allocated // last line absorbs the remainder
			} else {
				share = money.Amount(math.Round(float64(basket) * float64(l.net) / float64(sumNet)))
			}
			allocated += share
		}

		taxable := l.net - share
		if taxable < 0 {
			taxable = 0
		}

		var tax money.Amount
		if settings.TaxInclusive {
			tax = taxable.TaxOnInclusive(l.rateBP)
		} else {
			tax = taxable.Pct(l.rateBP)
		}
		totalTax += tax
		lineTotals += taxable

		if _, err := tx.ExecContext(ctx,
			`UPDATE sale_items SET tax_cents = ?, total_cents = ? WHERE id = ?`,
			int64(tax), int64(taxable), l.id); err != nil {
			return wrap("update line totals", err)
		}
	}

	total := lineTotals
	if !settings.TaxInclusive {
		total += totalTax
	}

	_, err = tx.ExecContext(ctx, `
		UPDATE sales SET subtotal_cents = ?, discount_cents = ?, tax_cents = ?, total_cents = ?, cost_cents = ?
		WHERE id = ?`,
		int64(subtotal), int64(lineDisc+basket), int64(totalTax), int64(total), int64(totalCost), saleID)
	return wrap("update sale totals", err)
}

// recalcPublic runs the totals calculation in a transaction of its own, for
// callers outside the cart-editing path.
func (s *Store) recalcPublic(ctx context.Context, saleID int64) error {
	return s.db.Tx(ctx, func(tx *sql.Tx) error { return s.recalc(ctx, tx, saleID) })
}

// --- hold and recall --------------------------------------------------------

// HoldCart parks the active basket under a label so the cashier can serve the
// next customer and come back to it.
func (s *Store) HoldCart(ctx context.Context, cartID int64, label string) error {
	label = strings.TrimSpace(label)
	if label == "" {
		label = "Hold " + time.Now().Format("15:04:05")
	}
	var items int
	if err := s.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM sale_items WHERE sale_id = ?`, cartID).Scan(&items); err != nil {
		return wrap("count cart lines", err)
	}
	if items == 0 {
		return fmt.Errorf("hold sale: %w: the basket is empty", ErrConflict)
	}
	_, err := s.db.ExecContext(ctx,
		`UPDATE sales SET hold_label = ? WHERE id = ? AND status = 'held'`, label, cartID)
	return wrap("hold sale", err)
}

// HeldSales lists parked baskets.
func (s *Store) HeldSales(ctx context.Context) ([]models.Sale, error) {
	rows, err := s.db.QueryContext(ctx,
		saleSelect+` WHERE s.status = 'held' AND s.hold_label <> '' ORDER BY s.id DESC`)
	if err != nil {
		return nil, wrap("list held sales", err)
	}
	defer rows.Close()

	var out []models.Sale
	for rows.Next() {
		sale, err := scanSale(rows)
		if err != nil {
			return nil, wrap("scan held sale", err)
		}
		out = append(out, sale)
	}
	if err := rows.Err(); err != nil {
		return nil, wrap("iterate held sales", err)
	}
	for i := range out {
		items, err := s.saleItems(ctx, out[i].ID)
		if err != nil {
			return nil, err
		}
		out[i].Items = items
	}
	return out, nil
}

// ResumeCart makes a parked basket active again, parking whatever the cashier
// currently has open if it is not empty and discarding it if it is.
func (s *Store) ResumeCart(ctx context.Context, userID, saleID int64) error {
	return s.db.Tx(ctx, func(tx *sql.Tx) error {
		var (
			currentID int64
			items     int
		)
		err := tx.QueryRowContext(ctx, `
			SELECT s.id, (SELECT COUNT(*) FROM sale_items i WHERE i.sale_id = s.id)
			FROM sales s WHERE s.user_id = ? AND s.status = 'held' AND s.hold_label = ''
			ORDER BY s.id DESC LIMIT 1`, userID).Scan(&currentID, &items)
		if err == nil && currentID != saleID {
			if items == 0 {
				if _, err := tx.ExecContext(ctx, `DELETE FROM sales WHERE id = ?`, currentID); err != nil {
					return wrap("discard empty cart", err)
				}
			} else {
				if _, err := tx.ExecContext(ctx,
					`UPDATE sales SET hold_label = ? WHERE id = ?`,
					"Hold "+time.Now().Format("15:04:05"), currentID); err != nil {
					return wrap("park current cart", err)
				}
			}
		} else if err != nil && err != sql.ErrNoRows {
			return wrap("find current cart", err)
		}

		res, err := tx.ExecContext(ctx,
			`UPDATE sales SET hold_label = '', user_id = ? WHERE id = ? AND status = 'held'`, userID, saleID)
		if err != nil {
			return wrap("resume sale", err)
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return fmt.Errorf("resume sale: %w", ErrNotFound)
		}
		return nil
	})
}

// DeleteHeldSale discards a parked basket.
func (s *Store) DeleteHeldSale(ctx context.Context, saleID int64) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM sales WHERE id = ? AND status = 'held'`, saleID)
	if err != nil {
		return wrap("delete held sale", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("delete held sale: %w", ErrNotFound)
	}
	return nil
}

// --- checkout ---------------------------------------------------------------

// Tender is one payment offered at checkout.
type Tender struct {
	Method    string
	Amount    money.Amount
	Reference string
}

// CheckoutResult reports what happened at the end of a sale.
type CheckoutResult struct {
	Sale   models.Sale
	Change money.Amount
	Points int64
}

// Checkout completes a basket: it validates payment covers the total, writes
// the payments, decrements stock, awards loyalty points, and assigns the
// receipt number. Everything happens in one transaction, so a failure part way
// through leaves the basket exactly as it was.
func (s *Store) Checkout(ctx context.Context, cartID, userID, shiftID int64, tenders []Tender) (CheckoutResult, error) {
	settings, err := s.Settings(ctx)
	if err != nil {
		return CheckoutResult{}, err
	}

	var (
		saleID int64
		change money.Amount
		points int64
	)
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		if err := requireHeld(ctx, tx, cartID); err != nil {
			return err
		}
		// Price the basket one last time before taking money for it. A basket
		// held since yesterday must be charged at today's offers, not at the
		// ones that happened to be running when it was first rung up.
		if err := s.repriceCart(ctx, tx, cartID); err != nil {
			return err
		}
		if err := s.recalc(ctx, tx, cartID); err != nil {
			return err
		}

		var (
			total      int64
			customerID sql.NullInt64
		)
		if err := tx.QueryRowContext(ctx,
			`SELECT total_cents, customer_id FROM sales WHERE id = ?`, cartID).Scan(&total, &customerID); err != nil {
			return wrap("load sale total", err)
		}

		var items int
		if err := tx.QueryRowContext(ctx,
			`SELECT COUNT(*) FROM sale_items WHERE sale_id = ?`, cartID).Scan(&items); err != nil {
			return wrap("count sale lines", err)
		}
		if items == 0 {
			return fmt.Errorf("checkout: %w: the basket is empty", ErrConflict)
		}

		var paid money.Amount
		var cashPaid money.Amount
		for _, t := range tenders {
			if t.Amount <= 0 {
				continue
			}
			paid += t.Amount
			if t.Method == "cash" {
				cashPaid += t.Amount
			}
		}
		due := money.Amount(total)
		if paid < due {
			return fmt.Errorf("checkout: %w: %s still due", ErrConflict, (due - paid).String())
		}

		// Only cash can produce change; card and mobile tenders are charged for
		// exactly what they cover.
		change = paid - due
		if change > 0 && cashPaid < change {
			return fmt.Errorf("checkout: %w: non-cash payments cannot exceed the amount due", ErrConflict)
		}

		now := nowString()
		stmt, err := tx.PrepareContext(ctx,
			`INSERT INTO payments (sale_id, method, amount_cents, reference, created_at) VALUES (?, ?, ?, ?, ?)`)
		if err != nil {
			return wrap("prepare payment", err)
		}
		defer stmt.Close()
		for _, t := range tenders {
			if t.Amount <= 0 {
				continue
			}
			if _, err := stmt.ExecContext(ctx, cartID, t.Method, int64(t.Amount), t.Reference, now); err != nil {
				return wrap("record payment", err)
			}
		}

		// Decrement stock line by line through the ledger.
		lineRows, err := tx.QueryContext(ctx,
			`SELECT COALESCE(product_id, 0), qty, unit_cost_cents FROM sale_items WHERE sale_id = ?`, cartID)
		if err != nil {
			return wrap("load lines for stock", err)
		}
		type stockLine struct {
			productID int64
			qty       float64
			cost      int64
		}
		var stockLines []stockLine
		for lineRows.Next() {
			var l stockLine
			if err := lineRows.Scan(&l.productID, &l.qty, &l.cost); err != nil {
				lineRows.Close()
				return wrap("scan line for stock", err)
			}
			stockLines = append(stockLines, l)
		}
		lineRows.Close()
		if err := lineRows.Err(); err != nil {
			return wrap("iterate lines for stock", err)
		}

		seq, err := nextCounter(ctx, tx, "receipt")
		if err != nil {
			return err
		}
		receiptNo := fmt.Sprintf("%s%06d", settings.ReceiptPrefix, seq)

		for _, l := range stockLines {
			if l.productID == 0 {
				continue
			}
			if err := applyStock(ctx, tx, StockChange{
				ProductID: l.productID,
				Kind:      models.MoveSale,
				QtyDelta:  -l.qty,
				UnitCost:  money.Amount(l.cost),
				RefType:   "sale",
				RefID:     cartID,
				Note:      receiptNo,
				UserID:    userID,
			}); err != nil {
				return err
			}
		}

		if _, err := tx.ExecContext(ctx, `
			UPDATE sales SET receipt_no = ?, status = 'completed', shift_id = ?, user_id = ?,
				paid_cents = ?, change_cents = ?, hold_label = '', completed_at = ?
			WHERE id = ?`,
			receiptNo, idArg(shiftID), userID, int64(paid), int64(change), now, cartID); err != nil {
			return wrap("complete sale", err)
		}

		if customerID.Valid && customerID.Int64 > 0 && settings.LoyaltyRate > 0 {
			points = int64(math.Floor(due.Float() * settings.LoyaltyRate))
			if points > 0 {
				if _, err := tx.ExecContext(ctx,
					`UPDATE customers SET points = points + ? WHERE id = ?`, points, customerID.Int64); err != nil {
					return wrap("award loyalty points", err)
				}
			}
		}

		saleID = cartID

		// The books are written in the same transaction as the sale, so they
		// cannot end up disagreeing about whether it happened.
		if err := s.postSale(ctx, tx, cartID, userID); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		return CheckoutResult{}, err
	}

	sale, err := s.Sale(ctx, saleID)
	if err != nil {
		return CheckoutResult{}, err
	}
	return CheckoutResult{Sale: sale, Change: change, Points: points}, nil
}

// --- history ----------------------------------------------------------------

// SaleFilter narrows a sales listing.
type SaleFilter struct {
	Search     string
	Status     string
	UserID     int64
	ShiftID    int64
	CustomerID int64
	From       *time.Time
	To         *time.Time
	Limit      int
	Offset     int
}

func (f SaleFilter) where() (string, []any) {
	clauses := []string{"s.status <> 'held'"}
	var args []any

	if f.Status != "" && f.Status != "all" {
		clauses = append(clauses, "s.status = ?")
		args = append(args, f.Status)
	}
	if q := strings.TrimSpace(f.Search); q != "" {
		like := "%" + strings.ToLower(q) + "%"
		clauses = append(clauses, `(LOWER(s.receipt_no) LIKE ? OR LOWER(COALESCE(c.name, '')) LIKE ?
			OR EXISTS (SELECT 1 FROM sale_items i WHERE i.sale_id = s.id AND LOWER(i.name) LIKE ?))`)
		args = append(args, like, like, like)
	}
	if f.UserID > 0 {
		clauses = append(clauses, "s.user_id = ?")
		args = append(args, f.UserID)
	}
	if f.ShiftID > 0 {
		clauses = append(clauses, "s.shift_id = ?")
		args = append(args, f.ShiftID)
	}
	if f.CustomerID > 0 {
		clauses = append(clauses, "s.customer_id = ?")
		args = append(args, f.CustomerID)
	}
	if f.From != nil {
		clauses = append(clauses, "s.created_at >= ?")
		args = append(args, formatTime(*f.From))
	}
	if f.To != nil {
		clauses = append(clauses, "s.created_at < ?")
		args = append(args, formatTime(*f.To))
	}
	return " WHERE " + strings.Join(clauses, " AND "), args
}

// Sales lists completed, voided, and refunded sales newest first.
func (s *Store) Sales(ctx context.Context, f SaleFilter) ([]models.Sale, error) {
	where, args := f.where()
	limit := f.Limit
	if limit <= 0 {
		limit = 50
	}
	q := saleSelect + where + ` ORDER BY s.id DESC LIMIT ` + strconv.Itoa(limit)
	if f.Offset > 0 {
		q += " OFFSET " + strconv.Itoa(f.Offset)
	}

	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, wrap("list sales", err)
	}
	defer rows.Close()

	var out []models.Sale
	for rows.Next() {
		sale, err := scanSale(rows)
		if err != nil {
			return nil, wrap("scan sale", err)
		}
		out = append(out, sale)
	}
	return out, wrap("iterate sales", rows.Err())
}

// CountSales returns how many sales match a filter, ignoring paging.
func (s *Store) CountSales(ctx context.Context, f SaleFilter) (int, error) {
	where, args := f.where()
	var n int
	err := s.db.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM sales s
		LEFT JOIN customers c ON c.id = s.customer_id`+where, args...).Scan(&n)
	return n, wrap("count sales", err)
}

// --- voids and refunds ------------------------------------------------------

// VoidSale reverses a completed sale in full, returning every unit to stock.
func (s *Store) VoidSale(ctx context.Context, saleID, userID int64, reason string) error {
	return s.db.Tx(ctx, func(tx *sql.Tx) error {
		var (
			status    string
			receiptNo string
			refunded  int64
		)
		if err := tx.QueryRowContext(ctx,
			`SELECT status, receipt_no, refunded_cents FROM sales WHERE id = ?`, saleID).
			Scan(&status, &receiptNo, &refunded); err != nil {
			return wrap("load sale to void", err)
		}
		if status != models.SaleCompleted {
			return fmt.Errorf("void sale: %w: only completed sales can be voided (this one is %s)", ErrConflict, status)
		}
		if refunded > 0 {
			return fmt.Errorf("void sale: %w: this sale has refunds, refund the rest instead", ErrConflict)
		}

		rows, err := tx.QueryContext(ctx,
			`SELECT COALESCE(product_id, 0), qty, unit_cost_cents FROM sale_items WHERE sale_id = ?`, saleID)
		if err != nil {
			return wrap("load lines to void", err)
		}
		type l struct {
			productID int64
			qty       float64
			cost      int64
		}
		var lines []l
		for rows.Next() {
			var x l
			if err := rows.Scan(&x.productID, &x.qty, &x.cost); err != nil {
				rows.Close()
				return wrap("scan line to void", err)
			}
			lines = append(lines, x)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return wrap("iterate lines to void", err)
		}

		for _, x := range lines {
			if x.productID == 0 {
				continue
			}
			if err := applyStock(ctx, tx, StockChange{
				ProductID: x.productID,
				Kind:      models.MoveVoid,
				QtyDelta:  x.qty,
				UnitCost:  money.Amount(x.cost),
				RefType:   "void",
				RefID:     saleID,
				Note:      receiptNo,
				UserID:    userID,
			}); err != nil {
				return err
			}
		}

		if _, err := tx.ExecContext(ctx,
			`UPDATE sales SET status = 'voided', voided_at = ?, voided_by = ?, void_reason = ? WHERE id = ?`,
			nowString(), userID, reason, saleID); err != nil {
			return wrap("void sale", err)
		}

		// The sale's posting is not deleted — it is reversed by a linked
		// compensating entry, so the history still shows what happened.
		return s.ReverseBySource(ctx, tx, models.SourceSale, saleID, time.Now(),
			"Void of "+receiptNo+": "+reason, userID)
	})
}

// RefundLine is one returned line requested by the cashier.
type RefundLine struct {
	SaleItemID int64
	Qty        float64
}

// RefundSale returns money for selected lines, restocks them when asked, and
// updates the sale's refunded total and status.
func (s *Store) RefundSale(ctx context.Context, saleID, userID, shiftID int64, lines []RefundLine, method, reason string, restock bool) (models.Refund, error) {
	var refundID int64
	err := s.db.Tx(ctx, func(tx *sql.Tx) error {
		var (
			status    string
			receiptNo string
			total     int64
			refunded  int64
		)
		if err := tx.QueryRowContext(ctx,
			`SELECT status, receipt_no, total_cents, refunded_cents FROM sales WHERE id = ?`, saleID).
			Scan(&status, &receiptNo, &total, &refunded); err != nil {
			return wrap("load sale to refund", err)
		}
		if status != models.SaleCompleted && status != models.SalePartialRefund {
			return fmt.Errorf("refund: %w: this sale is %s", ErrConflict, status)
		}

		// The tax and cost inside the refund are tracked alongside its value,
		// so the reversing posting can put each part back where it came from.
		var refundTotal, refundTax, refundCost money.Amount
		type applied struct {
			itemID    int64
			productID int64
			name      string
			qty       float64
			amount    money.Amount
			cost      money.Amount
		}
		var toApply []applied

		for _, l := range lines {
			if l.Qty <= 0 {
				continue
			}
			var (
				productID    sql.NullInt64
				name         string
				qty, already float64
				lineTotal    int64
				lineTax      int64
				cost         int64
			)
			err := tx.QueryRowContext(ctx, `
				SELECT product_id, name, qty, refunded_qty, total_cents, tax_cents, unit_cost_cents
				FROM sale_items WHERE id = ? AND sale_id = ?`, l.SaleItemID, saleID).
				Scan(&productID, &name, &qty, &already, &lineTotal, &lineTax, &cost)
			if err != nil {
				return wrap("load line to refund", err)
			}
			available := qty - already
			if l.Qty > available+1e-9 {
				return fmt.Errorf("refund: %w: only %s of %s remain to refund",
					ErrConflict, strconv.FormatFloat(available, 'f', -1, 64), name)
			}

			// Refund the line's share of what the customer actually paid,
			// including its tax, so the refund matches the receipt.
			perUnit := float64(lineTotal+refundTaxPart(lineTax, s.taxInclusive(ctx))) / qty
			amount := money.Amount(math.Round(perUnit * l.Qty))
			refundTotal += amount
			refundTax += money.Amount(math.Round(float64(lineTax) / qty * l.Qty))
			if restock {
				refundCost += money.Amount(cost).Mul(l.Qty)
			}

			toApply = append(toApply, applied{
				itemID:    l.SaleItemID,
				productID: productID.Int64,
				name:      name,
				qty:       l.Qty,
				amount:    amount,
				cost:      money.Amount(cost),
			})
		}

		if len(toApply) == 0 {
			return fmt.Errorf("refund: %w: choose at least one item to refund", ErrConflict)
		}
		if int64(refundTotal)+refunded > total {
			capped := money.Amount(total - refunded)
			if refundTotal > 0 {
				// Keep the tax share proportional to the amount actually given back.
				refundTax = money.Amount(math.Round(float64(refundTax) * float64(capped) / float64(refundTotal)))
			}
			refundTotal = capped
		}
		if refundTax > refundTotal {
			refundTax = refundTotal
		}

		res, err := tx.ExecContext(ctx, `
			INSERT INTO refunds (sale_id, shift_id, user_id, total_cents, tax_cents, cost_cents,
				method, reason, restock, created_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			saleID, idArg(shiftID), userID, int64(refundTotal), int64(refundTax), int64(refundCost),
			method, reason, boolInt(restock), nowString())
		if err != nil {
			return wrap("create refund", err)
		}
		refundID, _ = res.LastInsertId()

		for _, a := range toApply {
			if _, err := tx.ExecContext(ctx, `
				INSERT INTO refund_items (refund_id, sale_item_id, product_id, qty, amount_cents)
				VALUES (?, ?, ?, ?, ?)`,
				refundID, a.itemID, idArg(a.productID), a.qty, int64(a.amount)); err != nil {
				return wrap("create refund line", err)
			}
			if _, err := tx.ExecContext(ctx,
				`UPDATE sale_items SET refunded_qty = refunded_qty + ? WHERE id = ?`, a.qty, a.itemID); err != nil {
				return wrap("update refunded qty", err)
			}
			if restock && a.productID != 0 {
				if err := applyStock(ctx, tx, StockChange{
					ProductID: a.productID,
					Kind:      models.MoveRefund,
					QtyDelta:  a.qty,
					UnitCost:  a.cost,
					RefType:   "refund",
					RefID:     refundID,
					Note:      receiptNo,
					UserID:    userID,
				}); err != nil {
					return err
				}
			}
		}

		newRefunded := refunded + int64(refundTotal)
		newStatus := models.SalePartialRefund
		if newRefunded >= total {
			newStatus = models.SaleRefunded
		}
		if _, err := tx.ExecContext(ctx,
			`UPDATE sales SET refunded_cents = ?, status = ? WHERE id = ?`, newRefunded, newStatus, saleID); err != nil {
			return wrap("update sale refund total", err)
		}
		return s.postRefund(ctx, tx, refundID, userID)
	})
	if err != nil {
		return models.Refund{}, err
	}
	return s.Refund(ctx, refundID)
}

// refundTaxPart returns the tax to add back on top of a stored line total.
// With tax-inclusive pricing the tax is already inside total_cents.
func refundTaxPart(tax int64, inclusive bool) int64 {
	if inclusive {
		return 0
	}
	return tax
}

func (s *Store) taxInclusive(ctx context.Context) bool {
	st, err := s.Settings(ctx)
	if err != nil {
		return false
	}
	return st.TaxInclusive
}

// Refund loads one refund with its lines.
func (s *Store) Refund(ctx context.Context, id int64) (models.Refund, error) {
	var (
		r         models.Refund
		total     int64
		restock   int
		createdAt string
	)
	err := s.db.QueryRowContext(ctx, `
		SELECT r.id, r.sale_id, s.receipt_no, COALESCE(r.shift_id, 0), r.user_id, COALESCE(u.name, ''),
		       r.total_cents, r.method, r.reason, r.restock, r.created_at
		FROM refunds r
		JOIN sales s ON s.id = r.sale_id
		LEFT JOIN users u ON u.id = r.user_id
		WHERE r.id = ?`, id).
		Scan(&r.ID, &r.SaleID, &r.ReceiptNo, &r.ShiftID, &r.UserID, &r.UserName,
			&total, &r.Method, &r.Reason, &restock, &createdAt)
	if err != nil {
		return models.Refund{}, wrap("load refund", err)
	}
	r.Total = money.Amount(total)
	r.Restock = restock == 1
	r.CreatedAt = parseTime(createdAt)

	rows, err := s.db.QueryContext(ctx, `
		SELECT ri.id, ri.refund_id, ri.sale_item_id, COALESCE(ri.product_id, 0), si.name, ri.qty, ri.amount_cents
		FROM refund_items ri
		JOIN sale_items si ON si.id = ri.sale_item_id
		WHERE ri.refund_id = ? ORDER BY ri.id`, id)
	if err != nil {
		return models.Refund{}, wrap("list refund items", err)
	}
	defer rows.Close()
	for rows.Next() {
		var (
			it     models.RefundItem
			amount int64
		)
		if err := rows.Scan(&it.ID, &it.RefundID, &it.SaleItemID, &it.ProductID, &it.Name, &it.Qty, &amount); err != nil {
			return models.Refund{}, wrap("scan refund item", err)
		}
		it.Amount = money.Amount(amount)
		r.Items = append(r.Items, it)
	}
	return r, wrap("iterate refund items", rows.Err())
}

// Refunds lists recent refunds.
func (s *Store) Refunds(ctx context.Context, limit int) ([]models.Refund, error) {
	if limit <= 0 {
		limit = 50
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT r.id, r.sale_id, s.receipt_no, COALESCE(r.shift_id, 0), r.user_id, COALESCE(u.name, ''),
		       r.total_cents, r.method, r.reason, r.restock, r.created_at
		FROM refunds r
		JOIN sales s ON s.id = r.sale_id
		LEFT JOIN users u ON u.id = r.user_id
		ORDER BY r.id DESC LIMIT `+strconv.Itoa(limit))
	if err != nil {
		return nil, wrap("list refunds", err)
	}
	defer rows.Close()

	var out []models.Refund
	for rows.Next() {
		var (
			r         models.Refund
			total     int64
			restock   int
			createdAt string
		)
		if err := rows.Scan(&r.ID, &r.SaleID, &r.ReceiptNo, &r.ShiftID, &r.UserID, &r.UserName,
			&total, &r.Method, &r.Reason, &restock, &createdAt); err != nil {
			return nil, wrap("scan refund", err)
		}
		r.Total = money.Amount(total)
		r.Restock = restock == 1
		r.CreatedAt = parseTime(createdAt)
		out = append(out, r)
	}
	return out, wrap("iterate refunds", rows.Err())
}
