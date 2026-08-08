package server

import (
	"bytes"
	"errors"
	"net/http"
	"strings"

	"github.com/channyeintun/pos/internal/models"
	"github.com/channyeintun/pos/internal/money"
	"github.com/channyeintun/pos/internal/photo"
	"github.com/channyeintun/pos/internal/store"
)

const productPageSize = 40

// productFilterFrom reads the shared product list filters off the query string.
func productFilterFrom(r *http.Request) store.ProductFilter {
	page := int(queryInt(r, "page"))
	if page < 1 {
		page = 1
	}
	return store.ProductFilter{
		Search:          queryString(r, "q"),
		CategoryID:      queryInt(r, "category"),
		SupplierID:      queryInt(r, "supplier"),
		Stock:           queryString(r, "stock"),
		IncludeInactive: queryString(r, "archived") == "1",
		Sort:            queryString(r, "sort"),
		Limit:           productPageSize,
		Offset:          (page - 1) * productPageSize,
	}
}

func (s *Server) productListData(r *http.Request) (map[string]any, error) {
	filter := productFilterFrom(r)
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
	suppliers, err := s.store.Suppliers(r.Context(), false)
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
		"Suppliers":  suppliers,
		"Filter":     filter,
	}, nil
}

func (s *Server) getProducts(w http.ResponseWriter, r *http.Request) {
	data, err := s.productListData(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	data["Title"] = s.tr(r).T("common.products")
	data["Nav"] = "products"
	s.renderPage(w, r, "products", data)
}

// getProductRows serves the filtered table body plus its summary bar, which
// the client pulls apart with hx-select-oob so the filters never re-render.
func (s *Server) getProductRows(w http.ResponseWriter, r *http.Request) {
	data, err := s.productListData(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.renderFragment(w, r, "products", "product_results", data)
}

func (s *Server) getProduct(w http.ResponseWriter, r *http.Request) {
	product, err := s.store.Product(r.Context(), pathID(r, "id"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	barcodes, err := s.store.ProductBarcodes(r.Context(), product.ID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	movements, err := s.store.StockMovements(r.Context(), store.MovementFilter{ProductID: product.ID, Limit: 25})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	onOrder, err := s.store.OnOrder(r.Context(), product.ID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	// Offers aimed straight at this product and offers it inherits from its
	// category, together: "why is this ringing up at 1.49" is one question.
	promos, err := s.store.Promotions(r.Context(), store.PromotionFilter{ProductID: product.ID})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if product.CategoryID != 0 {
		byCategory, err := s.store.Promotions(r.Context(), store.PromotionFilter{CategoryID: product.CategoryID})
		if err != nil {
			s.fail(w, r, err)
			return
		}
		promos = append(promos, byCategory...)
	}

	s.renderPage(w, r, "product_detail", map[string]any{
		"Title":      product.Name,
		"Nav":        "products",
		"Product":    product,
		"Barcodes":   barcodes,
		"Movements":  movements,
		"OnOrder":    onOrder,
		"Promotions": promos,
	})
}

// getProductForm serves the create/edit dialog.
func (s *Server) getProductForm(w http.ResponseWriter, r *http.Request) {
	product := models.Product{
		Unit:       "ea",
		TrackStock: true,
		IsActive:   true,
		SKU:        s.store.NextSKU(r.Context()),
	}
	if id := pathID(r, "id"); id > 0 {
		loaded, err := s.store.Product(r.Context(), id)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		product = loaded
	} else if rates, err := s.store.TaxRates(r.Context()); err == nil {
		for _, t := range rates {
			if t.IsDefault {
				product.TaxRateID = t.ID
			}
		}
	}

	categories, err := s.store.Categories(r.Context(), false)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	suppliers, err := s.store.Suppliers(r.Context(), false)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	rates, err := s.store.TaxRates(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.renderFragment(w, r, "products", "product_form", map[string]any{
		"Product":    product,
		"Categories": categories,
		"Suppliers":  suppliers,
		"TaxRates":   rates,
		"IsNew":      product.ID == 0,
	})
}

func (s *Server) postProduct(w http.ResponseWriter, r *http.Request) {
	// The form carries an optional photograph, so the body is multipart. Cap it
	// before anything reads it: an oversized upload should cost us a rejection,
	// not the memory it would take to buffer.
	r.Body = http.MaxBytesReader(w, r.Body, photo.MaxUpload+1<<20)
	if err := parseProductForm(r); err != nil {
		s.toast(w, "error", s.tr(r).T("toast.image_too_big", photo.MaxUpload>>20))
		w.Header().Set("HX-Reswap", "none")
		w.WriteHeader(http.StatusOK)
		return
	}
	product := models.Product{
		ID:              pathID(r, "id"),
		SKU:             formString(r, "sku"),
		Barcode:         formString(r, "barcode"),
		Name:            formString(r, "name"),
		CategoryID:      formInt(r, "category_id"),
		SupplierID:      formInt(r, "supplier_id"),
		TaxRateID:       formInt(r, "tax_rate_id"),
		Unit:            formString(r, "unit"),
		Cost:            formMoney(r, "cost"),
		Price:           formMoney(r, "price"),
		ReorderLevel:    formFloat(r, "reorder_level"),
		ReorderQty:      formFloat(r, "reorder_qty"),
		TrackStock:      formBool(r, "track_stock"),
		IsOpenPrice:     formBool(r, "is_open_price"),
		IsAgeRestricted: formBool(r, "is_age_restricted"),
		MinAge:          int(formInt(r, "min_age")),
		IsFavorite:      formBool(r, "is_favorite"),
		Emoji:           formString(r, "emoji"),
		IsActive:        formBool(r, "is_active"),
	}
	if product.Unit == "" {
		product.Unit = "ea"
	}

	isNew := product.ID == 0
	id, err := s.store.SaveProduct(r.Context(), product)
	if err != nil {
		s.fail(w, r, err)
		return
	}

	// An opening stock figure on a brand new product goes through the ledger,
	// so the movement history explains where the units came from.
	if opening := formFloat(r, "opening_stock"); isNew && opening != 0 {
		if err := s.store.AdjustStock(r.Context(), store.StockChange{
			ProductID: id,
			Kind:      models.MoveReceive,
			QtyDelta:  opening,
			UnitCost:  product.Cost,
			RefType:   "opening",
			Note:      "Opening stock",
			UserID:    currentUser(r).ID,
		}); err != nil {
			s.fail(w, r, err)
			return
		}
	}

	// The photograph is handled after the save, because a new product has no id
	// to attach one to until it exists.
	if warning := s.applyProductImage(r, id); warning != "" {
		s.toast(w, "error", warning)
	}

	action := "updated"
	if isNew {
		action = "created"
	}
	s.store.Audit(r.Context(), currentUser(r).ID, "product "+action, "product", id, product.Name)
	s.toast(w, "success", s.tr(r).T("toast.product_saved", product.Name, action))
	s.closeModal(w)

	data, err := s.productListData(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.renderFragment(w, r, "products", "product_results", data)
}

func (s *Server) postArchiveProduct(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		s.fail(w, r, err)
		return
	}
	id := pathID(r, "id")
	active := formBool(r, "active")
	if err := s.store.SetProductActive(r.Context(), id, active); err != nil {
		s.fail(w, r, err)
		return
	}
	if active {
		s.toast(w, "success", s.tr(r).T("toast.product_restored"))
	} else {
		s.toast(w, "info", s.tr(r).T("toast.product_archived"))
	}
	data, err := s.productListData(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.renderFragment(w, r, "products", "product_results", data)
}

func (s *Server) postToggleFavorite(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		s.fail(w, r, err)
		return
	}
	id := pathID(r, "id")
	on, err := s.store.ToggleFavorite(r.Context(), id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	product, err := s.store.Product(r.Context(), id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if on {
		s.toast(w, "success", s.tr(r).T("toast.product_pinned", product.Name))
	} else {
		s.toast(w, "info", s.tr(r).T("toast.product_unpinned", product.Name))
	}
	s.renderFragment(w, r, "products", "favorite_button", map[string]any{"Product": product})
}

func (s *Server) postAddBarcode(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		s.fail(w, r, err)
		return
	}
	productID := pathID(r, "id")
	qty := formFloat(r, "qty")
	if qty <= 0 {
		qty = 1
	}
	err := s.store.AddProductBarcode(r.Context(), store.ProductBarcode{
		ProductID: productID,
		Barcode:   formString(r, "barcode"),
		Qty:       qty,
		Label:     formString(r, "label"),
	})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.toast(w, "success", s.tr(r).T("toast.barcode_added"))
	s.renderBarcodeList(w, r, productID)
}

func (s *Server) postDeleteBarcode(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		s.fail(w, r, err)
		return
	}
	productID := formInt(r, "product_id")
	if err := s.store.DeleteProductBarcode(r.Context(), pathID(r, "id")); err != nil {
		s.fail(w, r, err)
		return
	}
	s.toast(w, "info", s.tr(r).T("toast.barcode_removed"))
	s.renderBarcodeList(w, r, productID)
}

func (s *Server) renderBarcodeList(w http.ResponseWriter, r *http.Request, productID int64) {
	barcodes, err := s.store.ProductBarcodes(r.Context(), productID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	product, err := s.store.Product(r.Context(), productID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.renderFragment(w, r, "product_detail", "barcode_list", map[string]any{
		"Barcodes": barcodes,
		"Product":  product,
	})
}

// --- categories -------------------------------------------------------------

func (s *Server) categoryData(r *http.Request) (map[string]any, error) {
	categories, err := s.store.Categories(r.Context(), true)
	if err != nil {
		return nil, err
	}
	return map[string]any{"Categories": categories}, nil
}

func (s *Server) getCategories(w http.ResponseWriter, r *http.Request) {
	data, err := s.categoryData(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	data["Title"] = s.tr(r).T("common.categories")
	data["Nav"] = "products"
	s.renderPage(w, r, "categories", data)
}

func (s *Server) postCategory(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		s.fail(w, r, err)
		return
	}
	category := models.Category{
		ID:        pathID(r, "id"),
		Name:      formString(r, "name"),
		Color:     formString(r, "color"),
		Icon:      formString(r, "icon"),
		SortOrder: int(formInt(r, "sort_order")),
		IsActive:  formBool(r, "is_active"),
	}
	if category.Color == "" {
		category.Color = "#64748b"
	}
	if _, err := s.store.SaveCategory(r.Context(), category); err != nil {
		s.fail(w, r, err)
		return
	}
	s.toast(w, "success", s.tr(r).T("toast.category_saved"))
	s.closeModal(w)

	data, err := s.categoryData(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.renderFragment(w, r, "categories", "category_list", data)
}

func (s *Server) postDeleteCategory(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		s.fail(w, r, err)
		return
	}
	if err := s.store.DeleteCategory(r.Context(), pathID(r, "id")); err != nil {
		s.fail(w, r, err)
		return
	}
	s.toast(w, "info", s.tr(r).T("toast.category_deleted"))
	data, err := s.categoryData(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.renderFragment(w, r, "categories", "category_list", data)
}

// --- suppliers --------------------------------------------------------------

func (s *Server) supplierData(r *http.Request) (map[string]any, error) {
	suppliers, err := s.store.Suppliers(r.Context(), true)
	if err != nil {
		return nil, err
	}
	return map[string]any{"Suppliers": suppliers}, nil
}

func (s *Server) getSuppliers(w http.ResponseWriter, r *http.Request) {
	data, err := s.supplierData(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	data["Title"] = s.tr(r).T("common.suppliers")
	data["Nav"] = "products"
	s.renderPage(w, r, "suppliers", data)
}

func (s *Server) postSupplier(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		s.fail(w, r, err)
		return
	}
	supplier := models.Supplier{
		ID:       pathID(r, "id"),
		Name:     formString(r, "name"),
		Contact:  formString(r, "contact"),
		Phone:    formString(r, "phone"),
		Email:    formString(r, "email"),
		Address:  formString(r, "address"),
		Notes:    formString(r, "notes"),
		IsActive: formBool(r, "is_active"),
	}
	if _, err := s.store.SaveSupplier(r.Context(), supplier); err != nil {
		s.fail(w, r, err)
		return
	}
	s.toast(w, "success", s.tr(r).T("toast.supplier_saved"))
	s.closeModal(w)

	data, err := s.supplierData(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.renderFragment(w, r, "suppliers", "supplier_list", data)
}

func (s *Server) postDeleteSupplier(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		s.fail(w, r, err)
		return
	}
	if err := s.store.DeleteSupplier(r.Context(), pathID(r, "id")); err != nil {
		s.fail(w, r, err)
		return
	}
	s.toast(w, "info", s.tr(r).T("toast.supplier_deleted"))
	data, err := s.supplierData(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.renderFragment(w, r, "suppliers", "supplier_list", data)
}

// priceHint renders a suggested retail price at a target margin, used by the
// product form's margin helper.
func priceHint(cost money.Amount, marginPct float64) string {
	if marginPct >= 100 {
		return ""
	}
	price := money.Amount(float64(cost) / (1 - marginPct/100))
	return price.Plain()
}

// --- product images ----------------------------------------------------------

// postProductImage accepts a photograph for a product.
//
// Nothing the client sends is stored: the upload is decoded to pixels and
// re-encoded by the photo package, so what reaches the database is bytes this
// process wrote. The declared content type and the filename are both ignored —
// the only thing that decides whether a file is an image is whether it decodes
// as one.
func (s *Server) postProductImage(w http.ResponseWriter, r *http.Request) {
	id := pathID(r, "id")
	product, err := s.store.Product(r.Context(), id)
	if err != nil {
		s.fail(w, r, err)
		return
	}

	// Cap the body before anything reads it, so an enormous upload cannot spend
	// the server's memory on its way to being rejected.
	r.Body = http.MaxBytesReader(w, r.Body, photo.MaxUpload+1024)
	file, _, err := r.FormFile("image")
	if err != nil {
		s.toast(w, "error", s.tr(r).T("toast.image_missing"))
		w.Header().Set("HX-Reswap", "none")
		w.WriteHeader(http.StatusOK)
		return
	}
	defer file.Close()

	rendition, err := photo.Process(file)
	if err != nil {
		s.log.Info("rejected product image", "product", id, "error", err)
		switch {
		case errors.Is(err, photo.ErrTooLarge):
			s.toast(w, "error", s.tr(r).T("toast.image_dimensions"))
		case errors.Is(err, photo.ErrUnsupported):
			s.toast(w, "error", s.tr(r).T("toast.image_unsupported"))
		default:
			s.toast(w, "error", s.tr(r).T("toast.image_too_big",
				photo.MaxUpload>>20))
		}
		w.Header().Set("HX-Reswap", "none")
		w.WriteHeader(http.StatusOK)
		return
	}

	if err := s.store.SetProductImage(r.Context(), id, rendition); err != nil {
		s.fail(w, r, err)
		return
	}
	s.store.Audit(r.Context(), currentUser(r).ID, "product image set", "product", id, product.Name)
	s.toast(w, "success", s.tr(r).T("toast.image_saved", product.Name))
	s.renderProductImageCard(w, r, id)
}

// postDeleteProductImage drops a product's photograph.
func (s *Server) postDeleteProductImage(w http.ResponseWriter, r *http.Request) {
	id := pathID(r, "id")
	if err := s.store.DeleteProductImage(r.Context(), id); err != nil {
		s.fail(w, r, err)
		return
	}
	s.store.Audit(r.Context(), currentUser(r).ID, "product image removed", "product", id, "")
	s.toast(w, "info", s.tr(r).T("toast.image_removed"))
	s.renderProductImageCard(w, r, id)
}

func (s *Server) renderProductImageCard(w http.ResponseWriter, r *http.Request, id int64) {
	product, err := s.store.Product(r.Context(), id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.renderFragment(w, r, "products", "product_image_field",
		s.view(r, map[string]any{"Product": product}))
}

// getProductImage serves a stored rendition.
//
// The bytes were encoded by this process, so the content type is a fact rather
// than a guess. They are immutable for a given hash — a new photograph gets a
// new hash and therefore a new URL — which is what makes the long cache safe.
func (s *Server) getProductImage(w http.ResponseWriter, r *http.Request) {
	thumb := queryString(r, "size") != "full"
	img, err := s.store.ProductImage(r.Context(), pathID(r, "id"), thumb)
	if err != nil {
		http.NotFound(w, r)
		return
	}

	etag := `"` + img.Hash + boolSuffix(thumb) + `"`
	h := w.Header()
	h.Set("Content-Type", "image/jpeg")
	h.Set("ETag", etag)
	if queryString(r, "v") != "" {
		// private: this needs a session, so a shared proxy has no business
		// keeping a copy for the next person through it.
		h.Set("Cache-Control", "private, max-age=31536000, immutable")
	} else {
		h.Set("Cache-Control", "private, max-age=60")
	}
	if match := r.Header.Get("If-None-Match"); match == etag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	http.ServeContent(w, r, "", img.UpdatedAt, bytes.NewReader(img.Bytes))
}

func boolSuffix(thumb bool) string {
	if thumb {
		return "-t"
	}
	return "-f"
}

// parseProductForm reads the product dialog, which posts multipart because it
// can carry a photograph. ParseMultipartForm handles the urlencoded case too,
// so there is one path rather than a branch on the content type.
func parseProductForm(r *http.Request) error {
	if strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/form-data") {
		// Files above this stay on disk in a temp file rather than in memory.
		return r.ParseMultipartForm(4 << 20)
	}
	return r.ParseForm()
}

// applyProductImage handles the optional photograph on the product form. It
// returns a message to show the operator when the picture could not be used —
// the product itself is already saved by this point, and losing that because a
// photo was the wrong format would be the wrong trade.
func (s *Server) applyProductImage(r *http.Request, productID int64) string {
	if formBool(r, "remove_image") {
		if err := s.store.DeleteProductImage(r.Context(), productID); err != nil {
			s.log.Error("remove product image", "product", productID, "error", err)
			return s.tr(r).T("toast.image_failed")
		}
		return ""
	}
	if r.MultipartForm == nil {
		return ""
	}
	files := r.MultipartForm.File["image"]
	if len(files) == 0 || files[0].Size == 0 {
		return ""
	}
	file, err := files[0].Open()
	if err != nil {
		return s.tr(r).T("toast.image_failed")
	}
	defer file.Close()

	rendition, err := photo.Process(file)
	if err != nil {
		s.log.Info("rejected product image", "product", productID, "error", err)
		switch {
		case errors.Is(err, photo.ErrTooLarge):
			return s.tr(r).T("toast.image_dimensions")
		case errors.Is(err, photo.ErrUnsupported):
			return s.tr(r).T("toast.image_unsupported")
		default:
			return s.tr(r).T("toast.image_too_big", photo.MaxUpload>>20)
		}
	}
	if err := s.store.SetProductImage(r.Context(), productID, rendition); err != nil {
		s.log.Error("store product image", "product", productID, "error", err)
		return s.tr(r).T("toast.image_failed")
	}
	return ""
}
