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
)

// StockChange describes one movement to apply to the inventory ledger.
type StockChange struct {
	ProductID int64
	Kind      string
	QtyDelta  float64
	UnitCost  money.Amount
	RefType   string
	RefID     int64
	Note      string
	UserID    int64

	// At back-dates the movement. Only imports and seeded history set it;
	// everything else records the moment it happened.
	At *time.Time
}

// applyStock moves stock and appends to the ledger inside an existing
// transaction. Every stock change in the app funnels through here, so the
// ledger can always be replayed to explain the current balance.
func applyStock(ctx context.Context, tx *sql.Tx, c StockChange) error {
	var (
		track   int
		balance float64
	)
	err := tx.QueryRowContext(ctx,
		`SELECT track_stock, stock_qty FROM products WHERE id = ?`, c.ProductID).Scan(&track, &balance)
	if err != nil {
		return wrap("load product for stock change", err)
	}
	if track == 0 {
		// Untracked products (services, open-price keys) skip the ledger.
		return nil
	}

	balance += c.QtyDelta
	if _, err := tx.ExecContext(ctx,
		`UPDATE products SET stock_qty = ?, updated_at = ? WHERE id = ?`,
		balance, nowString(), c.ProductID); err != nil {
		return wrap("update stock", err)
	}

	at := nowString()
	if c.At != nil {
		at = formatTime(*c.At)
	}
	_, err = tx.ExecContext(ctx, `
		INSERT INTO stock_movements (product_id, kind, qty_delta, balance_after, unit_cost_cents,
			ref_type, ref_id, note, user_id, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		c.ProductID, c.Kind, c.QtyDelta, balance, int64(c.UnitCost),
		c.RefType, idArg(c.RefID), c.Note, idArg(c.UserID), at)
	return wrap("record stock movement", err)
}

// AdjustStock applies a manual correction, waste write-off, or stock count,
// and books the change in value against the reason for it.
func (s *Store) AdjustStock(ctx context.Context, c StockChange) error {
	if c.QtyDelta == 0 {
		return fmt.Errorf("adjust stock: %w: quantity cannot be zero", ErrConflict)
	}
	return s.db.Tx(ctx, func(tx *sql.Tx) error {
		if err := applyStock(ctx, tx, c); err != nil {
			return err
		}
		return s.postStockChange(ctx, tx, c)
	})
}

// postStockChange books the value of a stock movement, once the movement
// itself has been recorded. Sales, refunds, and voids are excluded because
// their inventory leg is already part of the sale's own entry.
func (s *Store) postStockChange(ctx context.Context, tx *sql.Tx, c StockChange) error {
	switch c.Kind {
	case models.MoveSale, models.MoveRefund, models.MoveVoid:
		return nil
	}

	var track int
	var cost int64
	err := tx.QueryRowContext(ctx,
		`SELECT track_stock, cost_cents FROM products WHERE id = ?`, c.ProductID).Scan(&track, &cost)
	if err != nil {
		return wrap("load product to post stock", err)
	}
	if track == 0 {
		return nil // untracked stock carries no value on the balance sheet
	}

	unitCost := c.UnitCost
	if unitCost == 0 {
		unitCost = money.Amount(cost)
	}
	at := time.Now()
	if c.At != nil {
		at = *c.At
	}
	memo := c.Note
	if memo == "" {
		memo = "Stock " + c.Kind
	}
	return s.postStockValue(ctx, tx, c.Kind, unitCost.Mul(c.QtyDelta), at, memo, c.RefType, c.RefID, c.UserID)
}

// CountStock sets an absolute on-hand figure from a physical count and records
// the difference as a movement.
func (s *Store) CountStock(ctx context.Context, productID int64, counted float64, userID int64, note string) (float64, error) {
	var delta float64
	err := s.db.Tx(ctx, func(tx *sql.Tx) error {
		var current float64
		if err := tx.QueryRowContext(ctx,
			`SELECT stock_qty FROM products WHERE id = ?`, productID).Scan(&current); err != nil {
			return wrap("load stock for count", err)
		}
		delta = counted - current
		if delta == 0 {
			return nil
		}
		change := StockChange{
			ProductID: productID,
			Kind:      models.MoveCount,
			QtyDelta:  delta,
			RefType:   "count",
			Note:      note,
			UserID:    userID,
		}
		if err := applyStock(ctx, tx, change); err != nil {
			return err
		}
		return s.postStockChange(ctx, tx, change)
	})
	return delta, err
}

// MovementFilter narrows the inventory ledger view.
type MovementFilter struct {
	ProductID int64
	Kind      string
	// RefType and RefID pull out the movements one document caused — every
	// delivery booked against a purchase order, say.
	RefType string
	RefID   int64
	From    *time.Time
	To      *time.Time
	Limit   int
}

// StockMovements returns ledger entries newest first.
func (s *Store) StockMovements(ctx context.Context, f MovementFilter) ([]models.StockMovement, error) {
	var (
		clauses []string
		args    []any
	)
	if f.ProductID > 0 {
		clauses = append(clauses, "m.product_id = ?")
		args = append(args, f.ProductID)
	}
	if f.Kind != "" {
		clauses = append(clauses, "m.kind = ?")
		args = append(args, f.Kind)
	}
	if f.RefType != "" {
		clauses = append(clauses, "m.ref_type = ?")
		args = append(args, f.RefType)
	}
	if f.RefID > 0 {
		clauses = append(clauses, "m.ref_id = ?")
		args = append(args, f.RefID)
	}
	if f.From != nil {
		clauses = append(clauses, "m.created_at >= ?")
		args = append(args, formatTime(*f.From))
	}
	if f.To != nil {
		clauses = append(clauses, "m.created_at < ?")
		args = append(args, formatTime(*f.To))
	}
	where := ""
	if len(clauses) > 0 {
		where = " WHERE " + strings.Join(clauses, " AND ")
	}
	limit := f.Limit
	if limit <= 0 {
		limit = 200
	}

	rows, err := s.db.QueryContext(ctx, `
		SELECT m.id, m.product_id, COALESCE(p.name, 'Deleted product'), COALESCE(p.sku, ''), m.kind,
		       m.qty_delta, m.balance_after, m.unit_cost_cents, m.ref_type, COALESCE(m.ref_id, 0),
		       m.note, COALESCE(m.user_id, 0), COALESCE(u.name, 'System'), m.created_at
		FROM stock_movements m
		LEFT JOIN products p ON p.id = m.product_id
		LEFT JOIN users u ON u.id = m.user_id`+where+`
		ORDER BY m.id DESC LIMIT `+strconv.Itoa(limit), args...)
	if err != nil {
		return nil, wrap("list stock movements", err)
	}
	defer rows.Close()

	var out []models.StockMovement
	for rows.Next() {
		var (
			m         models.StockMovement
			cost      int64
			createdAt string
		)
		if err := rows.Scan(&m.ID, &m.ProductID, &m.ProductName, &m.SKU, &m.Kind,
			&m.QtyDelta, &m.BalanceAfter, &cost, &m.RefType, &m.RefID,
			&m.Note, &m.UserID, &m.UserName, &createdAt); err != nil {
			return nil, wrap("scan stock movement", err)
		}
		m.UnitCost = money.Amount(cost)
		m.CreatedAt = parseTime(createdAt)
		out = append(out, m)
	}
	return out, wrap("iterate stock movements", rows.Err())
}

// --- purchase orders --------------------------------------------------------

const poSelect = `
	SELECT po.id, po.po_no, po.supplier_id, s.name, po.status, po.total_cents, po.expected_at,
	       po.notes, po.user_id, COALESCE(u.name, ''), po.created_at, po.received_at
	FROM purchase_orders po
	JOIN suppliers s ON s.id = po.supplier_id
	LEFT JOIN users u ON u.id = po.user_id`

func scanPO(sc interface{ Scan(...any) error }) (models.PurchaseOrder, error) {
	var (
		po         models.PurchaseOrder
		total      int64
		expectedAt sql.NullString
		receivedAt sql.NullString
		createdAt  string
	)
	err := sc.Scan(&po.ID, &po.PONo, &po.SupplierID, &po.SupplierName, &po.Status, &total,
		&expectedAt, &po.Notes, &po.UserID, &po.UserName, &createdAt, &receivedAt)
	if err != nil {
		return models.PurchaseOrder{}, err
	}
	po.Total = money.Amount(total)
	po.ExpectedAt = nullTime(expectedAt)
	po.ReceivedAt = nullTime(receivedAt)
	po.CreatedAt = parseTime(createdAt)
	return po, nil
}

// PurchaseOrders lists orders, optionally filtered by status.
func (s *Store) PurchaseOrders(ctx context.Context, status string, limit int) ([]models.PurchaseOrder, error) {
	q := poSelect
	var args []any
	switch status {
	case "":
		// all
	case "open":
		q += ` WHERE po.status IN ('draft', 'ordered', 'partial')`
	default:
		q += ` WHERE po.status = ?`
		args = append(args, status)
	}
	if limit <= 0 {
		limit = 100
	}
	q += ` ORDER BY po.id DESC LIMIT ` + strconv.Itoa(limit)

	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, wrap("list purchase orders", err)
	}
	defer rows.Close()

	var out []models.PurchaseOrder
	for rows.Next() {
		po, err := scanPO(rows)
		if err != nil {
			return nil, wrap("scan purchase order", err)
		}
		out = append(out, po)
	}
	return out, wrap("iterate purchase orders", rows.Err())
}

// PurchaseOrder loads one order with its lines.
func (s *Store) PurchaseOrder(ctx context.Context, id int64) (models.PurchaseOrder, error) {
	row := s.db.QueryRowContext(ctx, poSelect+` WHERE po.id = ?`, id)
	po, err := scanPO(row)
	if err != nil {
		return models.PurchaseOrder{}, wrap("load purchase order", err)
	}

	rows, err := s.db.QueryContext(ctx, `
		SELECT i.id, i.po_id, i.product_id, p.name, p.sku, p.unit, i.qty_ordered, i.qty_received, i.unit_cost_cents
		FROM purchase_order_items i
		JOIN products p ON p.id = i.product_id
		WHERE i.po_id = ? ORDER BY i.id`, id)
	if err != nil {
		return models.PurchaseOrder{}, wrap("list purchase order items", err)
	}
	defer rows.Close()

	for rows.Next() {
		var (
			it   models.PurchaseOrderItem
			cost int64
		)
		if err := rows.Scan(&it.ID, &it.POID, &it.ProductID, &it.Name, &it.SKU, &it.Unit,
			&it.QtyOrdered, &it.QtyReceived, &cost); err != nil {
			return models.PurchaseOrder{}, wrap("scan purchase order item", err)
		}
		it.UnitCost = money.Amount(cost)
		po.Items = append(po.Items, it)
	}
	return po, wrap("iterate purchase order items", rows.Err())
}

// POLine is a requested line on a new purchase order.
type POLine struct {
	ProductID int64
	Qty       float64
	UnitCost  money.Amount
}

// CreatePurchaseOrder writes a new order and its lines.
func (s *Store) CreatePurchaseOrder(ctx context.Context, supplierID, userID int64, expected *time.Time, notes string, lines []POLine) (models.PurchaseOrder, error) {
	if supplierID == 0 {
		return models.PurchaseOrder{}, fmt.Errorf("create purchase order: %w: choose a supplier", ErrConflict)
	}
	if !hasOrderableLine(lines) {
		return models.PurchaseOrder{}, fmt.Errorf("create purchase order: %w: add at least one product", ErrConflict)
	}

	var id int64
	err := s.db.Tx(ctx, func(tx *sql.Tx) error {
		var err error
		id, err = insertPurchaseOrder(ctx, tx, supplierID, userID, expected, notes, lines)
		return err
	})
	if err != nil {
		return models.PurchaseOrder{}, err
	}
	return s.PurchaseOrder(ctx, id)
}

// CreatePurchaseOrdersBySupplier turns a basket of replenishment suggestions
// into one order per supplier.
//
// A shop orders from four or five wholesalers, and the worksheet mixes them
// freely — the owner ticks what is running low, not who sells it. Splitting is
// therefore done here rather than asked of the owner, and the whole split
// happens in one transaction: raising two of three orders and then failing
// would leave the shop believing it had ordered something it had not.
func (s *Store) CreatePurchaseOrdersBySupplier(ctx context.Context, userID int64, expected *time.Time, notes string, lines []POLine) ([]models.PurchaseOrder, error) {
	if !hasOrderableLine(lines) {
		return nil, fmt.Errorf("create purchase orders: %w: choose at least one product to order", ErrConflict)
	}

	// Group in the order suppliers first appear, so the orders come back in the
	// same sequence the owner saw on the worksheet.
	var order []int64
	grouped := map[int64][]POLine{}
	for _, l := range lines {
		if l.Qty <= 0 {
			continue
		}
		var supplierID int64
		var name string
		err := s.db.QueryRowContext(ctx,
			`SELECT COALESCE(supplier_id, 0), name FROM products WHERE id = ?`, l.ProductID).
			Scan(&supplierID, &name)
		if err != nil {
			return nil, wrap("load product supplier", err)
		}
		if supplierID == 0 {
			return nil, fmt.Errorf("create purchase orders: %w: %s has no supplier, set one on the product first",
				ErrConflict, name)
		}
		if _, seen := grouped[supplierID]; !seen {
			order = append(order, supplierID)
		}
		grouped[supplierID] = append(grouped[supplierID], l)
	}

	var ids []int64
	err := s.db.Tx(ctx, func(tx *sql.Tx) error {
		ids = ids[:0]
		for _, supplierID := range order {
			id, err := insertPurchaseOrder(ctx, tx, supplierID, userID, expected, notes, grouped[supplierID])
			if err != nil {
				return err
			}
			ids = append(ids, id)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	out := make([]models.PurchaseOrder, 0, len(ids))
	for _, id := range ids {
		po, err := s.PurchaseOrder(ctx, id)
		if err != nil {
			return nil, err
		}
		out = append(out, po)
	}
	return out, nil
}

// insertPurchaseOrder writes one order and its lines inside an open
// transaction. Both entry points share it so a document number is allocated the
// same way whichever screen raised the order.
func insertPurchaseOrder(ctx context.Context, tx *sql.Tx, supplierID, userID int64, expected *time.Time, notes string, lines []POLine) (int64, error) {
	seq, err := nextCounter(ctx, tx, "po")
	if err != nil {
		return 0, err
	}
	poNo := fmt.Sprintf("PO-%05d", seq)

	var total money.Amount
	for _, l := range lines {
		if l.Qty > 0 {
			total += l.UnitCost.Mul(l.Qty)
		}
	}

	res, err := tx.ExecContext(ctx, `
		INSERT INTO purchase_orders (po_no, supplier_id, status, total_cents, expected_at, notes, user_id, created_at)
		VALUES (?, ?, 'ordered', ?, ?, ?, ?, ?)`,
		poNo, supplierID, int64(total), timeArg(expected), notes, userID, nowString())
	if err != nil {
		return 0, wrap("insert purchase order", err)
	}
	id, _ := res.LastInsertId()

	stmt, err := tx.PrepareContext(ctx, `
		INSERT INTO purchase_order_items (po_id, product_id, qty_ordered, qty_received, unit_cost_cents)
		VALUES (?, ?, ?, 0, ?)`)
	if err != nil {
		return 0, wrap("prepare purchase order item", err)
	}
	defer stmt.Close()
	for _, l := range lines {
		if l.Qty <= 0 {
			continue
		}
		if _, err := stmt.ExecContext(ctx, id, l.ProductID, l.Qty, int64(l.UnitCost)); err != nil {
			return 0, wrap("insert purchase order item", err)
		}
	}
	return id, nil
}

func hasOrderableLine(lines []POLine) bool {
	for _, l := range lines {
		if l.Qty > 0 {
			return true
		}
	}
	return false
}

// ReceiveLine records how much of one ordered line actually arrived.
type ReceiveLine struct {
	ItemID   int64
	Qty      float64
	UnitCost money.Amount
}

// ReceivePurchaseOrder books received goods into stock, updates the order
// status, and refreshes product costs from the latest invoice price.
//
// Partial deliveries are the normal case, not the exception: a wholesaler sends
// eighteen of the twenty-four cases and the rest next week. Receiving what
// turned up leaves the order open with the shortfall still showing, so the
// worksheet knows those units are still coming and does not order them again.
func (s *Store) ReceivePurchaseOrder(ctx context.Context, poID, userID int64, lines []ReceiveLine) error {
	for _, l := range lines {
		if l.Qty < 0 {
			return fmt.Errorf("receive purchase order: %w: a received quantity cannot be negative", ErrConflict)
		}
	}
	return s.db.Tx(ctx, func(tx *sql.Tx) error {
		var (
			status string
			poNo   string
		)
		if err := tx.QueryRowContext(ctx,
			`SELECT status, po_no FROM purchase_orders WHERE id = ?`, poID).Scan(&status, &poNo); err != nil {
			return wrap("load purchase order", err)
		}
		if status == "received" || status == "cancelled" {
			return fmt.Errorf("receive purchase order: %w: order is already %s", ErrConflict, status)
		}

		received := false
		var receivedValue money.Amount
		for _, l := range lines {
			if l.Qty <= 0 {
				continue
			}
			var (
				productID          int64
				ordered, alreadyIn float64
			)
			err := tx.QueryRowContext(ctx,
				`SELECT product_id, qty_ordered, qty_received FROM purchase_order_items WHERE id = ? AND po_id = ?`,
				l.ItemID, poID).Scan(&productID, &ordered, &alreadyIn)
			if err != nil {
				return wrap("load purchase order item", err)
			}
			if alreadyIn+l.Qty > ordered {
				// Over-delivery happens; accept it rather than blocking the
				// clerk, but never silently lose the extra units.
				ordered = alreadyIn + l.Qty
				if _, err := tx.ExecContext(ctx,
					`UPDATE purchase_order_items SET qty_ordered = ? WHERE id = ?`, ordered, l.ItemID); err != nil {
					return wrap("widen ordered qty", err)
				}
			}

			cost := l.UnitCost
			if cost <= 0 {
				var c int64
				if err := tx.QueryRowContext(ctx,
					`SELECT unit_cost_cents FROM purchase_order_items WHERE id = ?`, l.ItemID).Scan(&c); err != nil {
					return wrap("load item cost", err)
				}
				cost = money.Amount(c)
			}

			if _, err := tx.ExecContext(ctx,
				`UPDATE purchase_order_items SET qty_received = qty_received + ?, unit_cost_cents = ? WHERE id = ?`,
				l.Qty, int64(cost), l.ItemID); err != nil {
				return wrap("update received qty", err)
			}
			if _, err := tx.ExecContext(ctx,
				`UPDATE products SET cost_cents = ?, updated_at = ? WHERE id = ?`,
				int64(cost), nowString(), productID); err != nil {
				return wrap("update product cost", err)
			}
			if err := applyStock(ctx, tx, StockChange{
				ProductID: productID,
				Kind:      models.MoveReceive,
				QtyDelta:  l.Qty,
				UnitCost:  cost,
				RefType:   "purchase_order",
				RefID:     poID,
				Note:      poNo,
				UserID:    userID,
			}); err != nil {
				return err
			}
			received = true
			receivedValue += cost.Mul(l.Qty)
		}

		if !received {
			return fmt.Errorf("receive purchase order: %w: enter at least one received quantity", ErrConflict)
		}

		var outstanding int
		if err := tx.QueryRowContext(ctx,
			`SELECT COUNT(*) FROM purchase_order_items WHERE po_id = ? AND qty_received < qty_ordered`,
			poID).Scan(&outstanding); err != nil {
			return wrap("count outstanding lines", err)
		}
		newStatus, receivedAt := "partial", any(nil)
		if outstanding == 0 {
			newStatus, receivedAt = "received", nowString()
		}
		if _, err := tx.ExecContext(ctx, `
			UPDATE purchase_orders
			SET status = ?, received_at = ?,
			    total_cents = (SELECT COALESCE(SUM(CAST(ROUND(qty_ordered * unit_cost_cents) AS INTEGER)), 0)
			                   FROM purchase_order_items WHERE po_id = ?)
			WHERE id = ?`, newStatus, receivedAt, poID, poID); err != nil {
			return wrap("update purchase order status", err)
		}

		// Goods arriving create a debt: an invoice to pay and a matching
		// posting, so the shelves and the payables agree.
		var supplierID int64
		if err := tx.QueryRowContext(ctx,
			`SELECT supplier_id FROM purchase_orders WHERE id = ?`, poID).Scan(&supplierID); err != nil {
			return wrap("load purchase order supplier", err)
		}
		invoiceID, err := s.raiseSupplierInvoice(ctx, tx, supplierID, poID, receivedValue, poNo)
		if err != nil {
			return err
		}
		return s.postGoodsReceipt(ctx, tx, poID, invoiceID, receivedValue, time.Now(),
			"Goods received on "+poNo, userID)
	})
}

// CancelPurchaseOrder closes an order that will not be delivered.
func (s *Store) CancelPurchaseOrder(ctx context.Context, poID int64) error {
	res, err := s.db.ExecContext(ctx,
		`UPDATE purchase_orders SET status = 'cancelled' WHERE id = ? AND status IN ('draft', 'ordered', 'partial')`, poID)
	if err != nil {
		return wrap("cancel purchase order", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("cancel purchase order: %w: only open orders can be cancelled", ErrConflict)
	}
	return nil
}

// ClosePurchaseOrder settles an order the supplier will not finish delivering.
//
// The alternative — leaving it open forever — is worse than it sounds: every
// undelivered unit is counted as "on order", and the reorder worksheet
// subtracts it, so an abandoned order quietly stops the shop from buying the
// thing it is short of. Closing it short releases those units. What did arrive
// stays received, stays in stock, and stays on the books.
func (s *Store) ClosePurchaseOrder(ctx context.Context, poID int64) error {
	return s.db.Tx(ctx, func(tx *sql.Tx) error {
		var (
			status   string
			received int
		)
		if err := tx.QueryRowContext(ctx, `
			SELECT status, (SELECT COUNT(*) FROM purchase_order_items WHERE po_id = ? AND qty_received > 0)
			FROM purchase_orders WHERE id = ?`, poID, poID).Scan(&status, &received); err != nil {
			return wrap("load purchase order to close", err)
		}
		if status != "partial" {
			return fmt.Errorf("close purchase order: %w: only part-received orders can be closed short (this one is %s)",
				ErrConflict, status)
		}
		if received == 0 {
			return fmt.Errorf("close purchase order: %w: nothing has arrived, cancel it instead", ErrConflict)
		}

		// The shortfall is written onto the lines rather than left implied, so
		// the closed order still reads as what was really bought.
		if _, err := tx.ExecContext(ctx,
			`UPDATE purchase_order_items SET qty_ordered = qty_received WHERE po_id = ? AND qty_received < qty_ordered`,
			poID); err != nil {
			return wrap("trim undelivered lines", err)
		}
		_, err := tx.ExecContext(ctx, `
			UPDATE purchase_orders
			SET status = 'received', received_at = COALESCE(received_at, ?),
			    total_cents = (SELECT COALESCE(SUM(CAST(ROUND(qty_ordered * unit_cost_cents) AS INTEGER)), 0)
			                   FROM purchase_order_items WHERE po_id = ?)
			WHERE id = ?`, nowString(), poID, poID)
		return wrap("close purchase order", err)
	})
}

// PurchaseOrderDeliveries lists what actually arrived against an order and
// when, read back out of the stock ledger rather than kept a second time. Two
// records of the same delivery could disagree; one cannot.
func (s *Store) PurchaseOrderDeliveries(ctx context.Context, poID int64) ([]models.StockMovement, error) {
	return s.StockMovements(ctx, MovementFilter{
		Kind:    models.MoveReceive,
		RefType: "purchase_order",
		RefID:   poID,
		Limit:   200,
	})
}

// nextCounter is the transaction-scoped document number allocator.
func nextCounter(ctx context.Context, tx *sql.Tx, name string) (int64, error) {
	var v int64
	err := tx.QueryRowContext(ctx, `
		INSERT INTO counters (name, value) VALUES (?, 1)
		ON CONFLICT (name) DO UPDATE SET value = value + 1
		RETURNING value`, name).Scan(&v)
	if err != nil {
		return 0, wrap("allocate document number", err)
	}
	return v, nil
}
