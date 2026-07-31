package server

import (
	"fmt"
	"net/http"
	"time"

	"github.com/channyeintun/pos/internal/models"
	"github.com/channyeintun/pos/internal/money"
	"github.com/channyeintun/pos/internal/store"
)

func (s *Server) inventoryData(r *http.Request) (map[string]any, error) {
	filter := productFilterFrom(r)
	filter.Sort = queryString(r, "sort")
	if filter.Sort == "" {
		filter.Sort = "stock"
	}
	products, err := s.store.Products(r.Context(), filter)
	if err != nil {
		return nil, err
	}
	total, err := s.store.CountProducts(r.Context(), filter)
	if err != nil {
		return nil, err
	}
	categories, err := s.store.Categories(r.Context(), false)
	if err != nil {
		return nil, err
	}
	valuation, err := s.store.InventoryValuation(r.Context())
	if err != nil {
		return nil, err
	}

	page := filter.Offset/productPageSize + 1
	pages := (total + productPageSize - 1) / productPageSize
	return map[string]any{
		"Products":   products,
		"Total":      total,
		"Page":       page,
		"Pages":      pages,
		"HasPrev":    page > 1,
		"HasNext":    page < pages,
		"Categories": categories,
		"Valuation":  valuation,
		"Filter":     filter,
	}, nil
}

func (s *Server) getInventory(w http.ResponseWriter, r *http.Request) {
	data, err := s.inventoryData(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	data["Title"] = s.tr(r).T("common.inventory")
	data["Nav"] = "inventory"
	s.renderPage(w, r, "inventory", data)
}

func (s *Server) getInventoryRows(w http.ResponseWriter, r *http.Request) {
	data, err := s.inventoryData(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.renderFragment(w, r, "inventory", "inventory_results", data)
}

// getAdjustForm opens the stock adjustment dialog for one product.
func (s *Server) getAdjustForm(w http.ResponseWriter, r *http.Request) {
	product, err := s.store.Product(r.Context(), queryInt(r, "product"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.renderFragment(w, r, "inventory", "adjust_modal", map[string]any{"Product": product})
}

// postAdjustStock books a correction, a waste write-off, or a delivery that
// arrived without a purchase order.
func (s *Server) postAdjustStock(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		s.fail(w, r, err)
		return
	}
	productID := formInt(r, "product_id")
	qty := formFloat(r, "qty")
	kind := formString(r, "kind")

	switch kind {
	case models.MoveWaste:
		// Waste is always a reduction, however the clerk typed it.
		qty = -abs(qty)
	case models.MoveReceive:
		qty = abs(qty)
	case models.MoveAdjust:
		// A signed value is meaningful here; leave it alone.
	default:
		s.fail(w, r, fmt.Errorf("adjust stock: %w: unknown movement type", store.ErrConflict))
		return
	}
	if qty == 0 {
		s.fail(w, r, fmt.Errorf("adjust stock: %w: enter a quantity", store.ErrConflict))
		return
	}

	product, err := s.store.Product(r.Context(), productID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	cost := product.Cost
	if raw := formString(r, "unit_cost"); raw != "" {
		if parsed, err := money.Parse(raw); err == nil && parsed > 0 {
			cost = parsed
		}
	}

	err = s.store.AdjustStock(r.Context(), store.StockChange{
		ProductID: productID,
		Kind:      kind,
		QtyDelta:  qty,
		UnitCost:  cost,
		RefType:   "manual",
		Note:      formString(r, "note"),
		UserID:    currentUser(r).ID,
	})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.store.Audit(r.Context(), currentUser(r).ID, "stock "+kind, "product", productID,
		fmt.Sprintf("%+g %s", qty, product.Name))
	s.toast(w, "success", s.tr(r).T("toast.stock_adjusted", product.Name, qty, product.Unit))
	s.closeModal(w)

	data, err := s.inventoryData(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.renderFragment(w, r, "inventory", "inventory_results", data)
}

// postCountStock records a physical count as an absolute figure.
func (s *Server) postCountStock(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		s.fail(w, r, err)
		return
	}
	productID := formInt(r, "product_id")
	counted := formFloat(r, "counted")

	delta, err := s.store.CountStock(r.Context(), productID, counted, currentUser(r).ID, formString(r, "note"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	product, _ := s.store.Product(r.Context(), productID)
	if delta == 0 {
		s.toast(w, "info", s.tr(r).T("toast.count_matched", product.Name))
	} else {
		s.toast(w, "success", s.tr(r).T("toast.stock_counted", product.Name, delta, product.Unit))
	}
	s.closeModal(w)

	data, err := s.inventoryData(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.renderFragment(w, r, "inventory", "inventory_results", data)
}

func (s *Server) getMovements(w http.ResponseWriter, r *http.Request) {
	filter := store.MovementFilter{
		ProductID: queryInt(r, "product"),
		Kind:      queryString(r, "kind"),
		Limit:     200,
	}
	if from, ok := queryDate(r, "from"); ok {
		filter.From = &from
	}
	if to, ok := queryDate(r, "to"); ok {
		end := to.AddDate(0, 0, 1)
		filter.To = &end
	}
	movements, err := s.store.StockMovements(r.Context(), filter)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	data := map[string]any{
		"Title":     s.tr(r).T("common.stock_movements"),
		"Nav":       "inventory",
		"Movements": movements,
		"Filter":    filter,
		"Kind":      filter.Kind,
	}
	if isHTMX(r) && r.Header.Get("HX-Target") == "movement-rows" {
		s.renderFragment(w, r, "movements", "movement_rows", data)
		return
	}
	s.renderPage(w, r, "movements", data)
}

func abs(v float64) float64 {
	if v < 0 {
		return -v
	}
	return v
}

// --- purchasing -------------------------------------------------------------

func (s *Server) getPurchasing(w http.ResponseWriter, r *http.Request) {
	status := queryString(r, "status")
	orders, err := s.store.PurchaseOrders(r.Context(), status, 100)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	suppliers, err := s.store.Suppliers(r.Context(), false)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	lowStock, err := s.store.SuggestReorder(r.Context(), 0)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.renderPage(w, r, "purchasing", map[string]any{
		"Title":     s.tr(r).T("common.purchasing"),
		"Nav":       "purchasing",
		"Orders":    orders,
		"Suppliers": suppliers,
		"LowStock":  lowStock,
		"Status":    status,
	})
}

// getNewPurchaseOrder opens the order builder, pre-filled with everything that
// is below its reorder level for the chosen supplier.
func (s *Server) getNewPurchaseOrder(w http.ResponseWriter, r *http.Request) {
	suppliers, err := s.store.Suppliers(r.Context(), false)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	supplierID := queryInt(r, "supplier")
	if supplierID == 0 && len(suppliers) > 0 {
		supplierID = suppliers[0].ID
	}
	suggestions, err := s.store.SuggestReorder(r.Context(), supplierID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.renderFragment(w, r, "purchasing", "po_form", map[string]any{
		"Suppliers":  suppliers,
		"SupplierID": supplierID,
		"Lines":      suggestions,
		"Expected":   time.Now().AddDate(0, 0, 3).Format("2006-01-02"),
	})
}

// getPurchaseOrderLines refreshes just the line list when the supplier changes.
func (s *Server) getPurchaseOrderLines(w http.ResponseWriter, r *http.Request) {
	supplierID := queryInt(r, "supplier_id")
	suggestions, err := s.store.SuggestReorder(r.Context(), supplierID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.renderFragment(w, r, "purchasing", "po_lines", map[string]any{
		"Lines":      suggestions,
		"SupplierID": supplierID,
	})
}

func (s *Server) postPurchaseOrder(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		s.fail(w, r, err)
		return
	}
	supplierID := formInt(r, "supplier_id")

	var lines []store.POLine
	for i, id := range r.PostForm["product_id"] {
		productID, _ := parseInt(id)
		qty := formIndexFloat(r, "qty", i)
		if productID == 0 || qty <= 0 {
			continue
		}
		cost, _ := money.Parse(formIndex(r, "unit_cost", i))
		lines = append(lines, store.POLine{ProductID: productID, Qty: qty, UnitCost: cost})
	}

	var expected *time.Time
	if raw := formString(r, "expected_at"); raw != "" {
		if t, err := time.ParseInLocation("2006-01-02", raw, time.Local); err == nil {
			expected = &t
		}
	}

	po, err := s.store.CreatePurchaseOrder(r.Context(), supplierID, currentUser(r).ID, expected, formString(r, "notes"), lines)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.store.Audit(r.Context(), currentUser(r).ID, "purchase order created", "purchase_order", po.ID, po.PONo)
	s.toast(w, "success", s.tr(r).T("toast.po_raised", po.PONo, po.SupplierName))
	s.closeModal(w)
	w.Header().Set("HX-Redirect", fmt.Sprintf("/purchasing/%d", po.ID))
	w.WriteHeader(http.StatusOK)
}

func (s *Server) getPurchaseOrder(w http.ResponseWriter, r *http.Request) {
	po, err := s.store.PurchaseOrder(r.Context(), pathID(r, "id"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.renderPage(w, r, "purchase_order", map[string]any{
		"Title": po.PONo,
		"Nav":   "purchasing",
		"PO":    po,
	})
}

func (s *Server) postReceivePurchaseOrder(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		s.fail(w, r, err)
		return
	}
	poID := pathID(r, "id")

	var lines []store.ReceiveLine
	for i, id := range r.PostForm["item_id"] {
		itemID, _ := parseInt(id)
		qty := formIndexFloat(r, "qty_received", i)
		if itemID == 0 || qty <= 0 {
			continue
		}
		cost, _ := money.Parse(formIndex(r, "unit_cost", i))
		lines = append(lines, store.ReceiveLine{ItemID: itemID, Qty: qty, UnitCost: cost})
	}

	if err := s.store.ReceivePurchaseOrder(r.Context(), poID, currentUser(r).ID, lines); err != nil {
		s.fail(w, r, err)
		return
	}
	po, err := s.store.PurchaseOrder(r.Context(), poID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.store.Audit(r.Context(), currentUser(r).ID, "goods received", "purchase_order", poID, po.PONo)
	s.toast(w, "success", s.tr(r).T("toast.stock_received", po.PONo))
	s.renderFragment(w, r, "purchase_order", "po_detail", map[string]any{"PO": po})
}

func (s *Server) postCancelPurchaseOrder(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		s.fail(w, r, err)
		return
	}
	poID := pathID(r, "id")
	if err := s.store.CancelPurchaseOrder(r.Context(), poID); err != nil {
		s.fail(w, r, err)
		return
	}
	po, err := s.store.PurchaseOrder(r.Context(), poID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.toast(w, "info", s.tr(r).T("toast.po_cancelled", po.PONo))
	s.renderFragment(w, r, "purchase_order", "po_detail", map[string]any{"PO": po})
}
