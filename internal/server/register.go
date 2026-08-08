package server

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/channyeintun/pos/internal/models"
	"github.com/channyeintun/pos/internal/money"
	"github.com/channyeintun/pos/internal/store"
)

// cartData gathers everything the register's right-hand panel shows.
func (s *Server) cartData(r *http.Request) (map[string]any, error) {
	user := currentUser(r)
	cart, err := s.store.CurrentCart(r.Context(), user.ID)
	if err != nil {
		return nil, err
	}
	held, err := s.store.HeldSales(r.Context())
	if err != nil {
		return nil, err
	}
	methods, err := s.store.PaymentMethods(r.Context(), false)
	if err != nil {
		return nil, err
	}
	data := map[string]any{
		"Cart":      cart,
		"HeldSales": held,
		"HeldCount": len(held),
		"Methods":   methods,
		"Nav":       "register",
	}
	if cart.CustomerID != 0 {
		if c, err := s.store.Customer(r.Context(), cart.CustomerID); err == nil {
			data["CartCustomer"] = c
		}
	}
	return data, nil
}

// cartState re-renders the cart region. The client picks the pieces it needs
// out of this one response with hx-select / hx-select-oob, so a scan, a
// quantity change, and a discount all share the same server code path.
func (s *Server) cartState(w http.ResponseWriter, r *http.Request) {
	data, err := s.cartData(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.renderFragment(w, r, "register", "cart_state", data)
}

func (s *Server) getRegister(w http.ResponseWriter, r *http.Request) {
	data, err := s.cartData(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	categories, err := s.store.Categories(r.Context(), false)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	category := queryInt(r, "category")
	products, err := s.store.Products(r.Context(), store.ProductFilter{
		CategoryID:    category,
		FavoritesOnly: category == 0,
		Limit:         60,
	})
	if err != nil {
		s.fail(w, r, err)
		return
	}

	data["Title"] = s.tr(r).T("common.register")
	data["Categories"] = categories
	data["GridProducts"] = products
	data["ActiveCategory"] = category
	s.renderPage(w, r, "register", data)
}

// getRegisterGrid swaps the product tiles when a category tab is chosen.
func (s *Server) getRegisterGrid(w http.ResponseWriter, r *http.Request) {
	category := queryInt(r, "category")
	products, err := s.store.Products(r.Context(), store.ProductFilter{
		CategoryID:    category,
		FavoritesOnly: category == 0,
		Limit:         60,
	})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	categories, err := s.store.Categories(r.Context(), false)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.renderFragment(w, r, "register", "grid_panel", map[string]any{
		"GridProducts":   products,
		"Categories":     categories,
		"ActiveCategory": category,
	})
}

// getRegisterSearch powers the type-ahead product finder.
func (s *Server) getRegisterSearch(w http.ResponseWriter, r *http.Request) {
	query := queryString(r, "q")
	if query == "" {
		s.renderFragment(w, r, "register", "search_results", map[string]any{"Results": nil, "Query": ""})
		return
	}
	products, err := s.store.Products(r.Context(), store.ProductFilter{Search: query, Limit: 24})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.renderFragment(w, r, "register", "search_results", map[string]any{
		"Results": products,
		"Query":   query,
	})
}

// postScan handles a barcode from the scanner or the keyboard. A scanner is
// just a fast keyboard, so this is the single hottest path in the app.
func (s *Server) postScan(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		s.fail(w, r, err)
		return
	}
	code := formString(r, "code")
	if code == "" {
		s.cartState(w, r)
		return
	}

	product, multiplier, err := s.store.ProductByBarcode(r.Context(), code)
	if err != nil {
		s.toast(w, "error", s.tr(r).T("toast.no_product_matches", code))
		s.trigger(w, "pos:scanMiss", map[string]string{"code": code})
		s.cartState(w, r)
		return
	}
	s.addProduct(w, r, product, multiplier, nil)
}

// postAddToCart adds a product chosen from the grid or the search results.
func (s *Server) postAddToCart(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		s.fail(w, r, err)
		return
	}
	productID := formInt(r, "product_id")
	product, err := s.store.Product(r.Context(), productID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	qty := formFloat(r, "qty")
	if qty == 0 {
		qty = 1
	}

	var override *money.Amount
	if raw := formString(r, "price"); raw != "" {
		amount, err := money.Parse(raw)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		override = &amount
	}
	s.addProduct(w, r, product, qty, override)
}

// addProduct is the shared tail of every "put this in the basket" path. It
// stops for an age check or an open price before touching the cart.
func (s *Server) addProduct(w http.ResponseWriter, r *http.Request, product models.Product, qty float64, override *money.Amount) {
	user := currentUser(r)
	confirmed := formBool(r, "confirmed")

	if product.IsOpenPrice && override == nil {
		s.divertToModal(w)
		s.renderFragment(w, r, "register", "price_prompt", map[string]any{
			"Product": product,
			"Qty":     qty,
		})
		return
	}
	if product.IsAgeRestricted && !confirmed {
		settings, _ := s.store.Settings(r.Context())
		minAge := product.MinAge
		if minAge == 0 {
			minAge = settings.DefaultMinAge
		}
		priceRaw := ""
		if override != nil {
			priceRaw = strconv.FormatFloat(override.Float(), 'f', 2, 64)
		}
		s.divertToModal(w)
		s.renderFragment(w, r, "register", "age_prompt", map[string]any{
			"Product":  product,
			"Qty":      qty,
			"MinAge":   minAge,
			"PriceRaw": priceRaw,
		})
		return
	}

	cart, err := s.store.CurrentCart(r.Context(), user.ID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if err := s.store.AddToCart(r.Context(), cart.ID, product.ID, qty, override); err != nil {
		s.fail(w, r, err)
		return
	}
	s.trigger(w, "pos:added", map[string]any{
		"name": product.Name,
		"qty":  qty,
	})
	// The add may have come from the age or open-price dialog; dismiss it.
	s.closeModal(w)
	s.cartState(w, r)
}

func (s *Server) postLineQty(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		s.fail(w, r, err)
		return
	}
	cart, err := s.store.CurrentCart(r.Context(), currentUser(r).ID)
	if err != nil {
		s.fail(w, r, err)
		return
	}

	qty := formFloat(r, "qty")
	if delta := formString(r, "delta"); delta != "" {
		step, _ := strconv.ParseFloat(delta, 64)
		for _, item := range cart.Items {
			if item.ID == pathID(r, "id") {
				qty = item.Qty + step
				break
			}
		}
	}
	if err := s.store.SetCartLineQty(r.Context(), cart.ID, pathID(r, "id"), qty); err != nil {
		s.fail(w, r, err)
		return
	}
	s.cartState(w, r)
}

func (s *Server) postLineRemove(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		s.fail(w, r, err)
		return
	}
	cart, err := s.store.CurrentCart(r.Context(), currentUser(r).ID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if err := s.store.SetCartLineQty(r.Context(), cart.ID, pathID(r, "id"), 0); err != nil {
		s.fail(w, r, err)
		return
	}
	s.cartState(w, r)
}

func (s *Server) postLinePrice(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		s.fail(w, r, err)
		return
	}
	cart, err := s.store.CurrentCart(r.Context(), currentUser(r).ID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if err := s.store.SetCartLinePrice(r.Context(), cart.ID, pathID(r, "id"), formMoney(r, "price")); err != nil {
		s.fail(w, r, err)
		return
	}
	s.closeModal(w)
	s.cartState(w, r)
}

func (s *Server) postLineDiscount(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		s.fail(w, r, err)
		return
	}
	cart, err := s.store.CurrentCart(r.Context(), currentUser(r).ID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	itemID := pathID(r, "id")

	discount := formMoney(r, "amount")
	if pct := formFloat(r, "percent"); pct > 0 {
		for _, item := range cart.Items {
			if item.ID == itemID {
				// Off the shelf price, not off a promoted one. "10% off" typed
				// at the counter means ten percent off the ticket, and taking it
				// off an already-reduced price would quietly compound two
				// discounts the cashier only meant to apply one of.
				discount = item.Shelf().Mul(item.Qty).Pct(int64(pct * 100))
				break
			}
		}
	}
	if err := s.store.SetCartLineDiscount(r.Context(), cart.ID, itemID, discount); err != nil {
		s.fail(w, r, err)
		return
	}
	s.closeModal(w)
	s.cartState(w, r)
}

func (s *Server) postCartDiscount(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		s.fail(w, r, err)
		return
	}
	cart, err := s.store.CurrentCart(r.Context(), currentUser(r).ID)
	if err != nil {
		s.fail(w, r, err)
		return
	}

	discount := formMoney(r, "amount")
	if pct := formFloat(r, "percent"); pct > 0 {
		discount = cart.Subtotal.Pct(int64(pct * 100))
	}
	if err := s.store.SetCartDiscount(r.Context(), cart.ID, discount); err != nil {
		s.fail(w, r, err)
		return
	}
	if discount > 0 {
		s.toast(w, "success", s.tr(r).T("toast.discount_applied", discount.String()))
	}
	s.closeModal(w)
	s.cartState(w, r)
}

func (s *Server) postCartCustomer(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		s.fail(w, r, err)
		return
	}
	cart, err := s.store.CurrentCart(r.Context(), currentUser(r).ID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if err := s.store.SetCartCustomer(r.Context(), cart.ID, formInt(r, "customer_id")); err != nil {
		s.fail(w, r, err)
		return
	}
	s.closeModal(w)
	s.cartState(w, r)
}

func (s *Server) postCartNote(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		s.fail(w, r, err)
		return
	}
	cart, err := s.store.CurrentCart(r.Context(), currentUser(r).ID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if err := s.store.SetCartNote(r.Context(), cart.ID, formString(r, "note")); err != nil {
		s.fail(w, r, err)
		return
	}
	s.closeModal(w)
	s.cartState(w, r)
}

func (s *Server) postCartClear(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		s.fail(w, r, err)
		return
	}
	cart, err := s.store.CurrentCart(r.Context(), currentUser(r).ID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if err := s.store.ClearCart(r.Context(), cart.ID); err != nil {
		s.fail(w, r, err)
		return
	}
	s.toast(w, "info", s.tr(r).T("toast.basket_cleared"))
	s.closeModal(w)
	s.cartState(w, r)
}

func (s *Server) postCartHold(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		s.fail(w, r, err)
		return
	}
	cart, err := s.store.CurrentCart(r.Context(), currentUser(r).ID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if err := s.store.HoldCart(r.Context(), cart.ID, formString(r, "label")); err != nil {
		s.fail(w, r, err)
		return
	}
	s.toast(w, "success", s.tr(r).T("toast.sale_held"))
	s.closeModal(w)
	s.cartState(w, r)
}

func (s *Server) getHeldSales(w http.ResponseWriter, r *http.Request) {
	held, err := s.store.HeldSales(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.renderFragment(w, r, "register", "held_modal", map[string]any{
		"HeldSales": held,
		"HeldCount": len(held),
	})
}

func (s *Server) postResumeHeld(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		s.fail(w, r, err)
		return
	}
	if err := s.store.ResumeCart(r.Context(), currentUser(r).ID, pathID(r, "id")); err != nil {
		s.fail(w, r, err)
		return
	}
	s.toast(w, "success", s.tr(r).T("toast.sale_resumed"))
	s.closeModal(w)
	s.cartState(w, r)
}

func (s *Server) postDeleteHeld(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		s.fail(w, r, err)
		return
	}
	if err := s.store.DeleteHeldSale(r.Context(), pathID(r, "id")); err != nil {
		s.fail(w, r, err)
		return
	}
	s.toast(w, "info", s.tr(r).T("toast.held_sale_discarded"))
	held, err := s.store.HeldSales(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.renderFragment(w, r, "register", "held_modal", map[string]any{
		"HeldSales": held,
		"HeldCount": len(held),
	})
}

// getCustomerLookup powers the loyalty search inside the register.
func (s *Server) getCustomerLookup(w http.ResponseWriter, r *http.Request) {
	customers, err := s.store.Customers(r.Context(), queryString(r, "q"), 12)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.renderFragment(w, r, "register", "customer_modal", map[string]any{
		"Customers": customers,
		"Query":     queryString(r, "q"),
	})
}

// getPayment opens the tender screen for the current basket.
func (s *Server) getPayment(w http.ResponseWriter, r *http.Request) {
	user := currentUser(r)
	cart, err := s.store.CurrentCart(r.Context(), user.ID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if len(cart.Items) == 0 {
		s.toast(w, "error", s.tr(r).T("toast.basket_empty_first"))
		w.Header().Set("HX-Reswap", "none")
		w.WriteHeader(http.StatusOK)
		return
	}
	if _, err := s.requireShift(r, user); err != nil {
		s.fail(w, r, err)
		return
	}
	methods, err := s.store.PaymentMethods(r.Context(), false)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.renderFragment(w, r, "register", "payment_modal", map[string]any{
		"Cart":      cart,
		"Methods":   methods,
		"QuickCash": quickCash(cart.Total),
	})
}

// quickCash suggests the notes a customer is likely to hand over.
func quickCash(total money.Amount) []money.Amount {
	if total <= 0 {
		return nil
	}
	out := []money.Amount{total}
	seen := map[money.Amount]bool{total: true}

	// Round up to the next 1, 5, 10, 20, 50, and 100 unit note.
	for _, step := range []int64{100, 500, 1000, 2000, 5000, 10000} {
		v := money.Amount(((int64(total) + step - 1) / step) * step)
		if v == total || seen[v] {
			continue
		}
		seen[v] = true
		out = append(out, v)
		if len(out) >= 5 {
			break
		}
	}
	return out
}

// postCheckout takes the tenders, completes the sale, and shows the receipt.
func (s *Server) postCheckout(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		s.fail(w, r, err)
		return
	}
	user := currentUser(r)
	cart, err := s.store.CurrentCart(r.Context(), user.ID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	shiftID, err := s.requireShift(r, user)
	if err != nil {
		s.fail(w, r, err)
		return
	}

	methods, err := s.store.PaymentMethods(r.Context(), false)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	var tenders []store.Tender
	for _, m := range methods {
		amount, err := money.Parse(r.PostFormValue("amount_" + m.Code))
		if err != nil {
			s.fail(w, r, fmt.Errorf("checkout: %w: %s amount is not a number", store.ErrConflict, m.Name))
			return
		}
		if amount <= 0 {
			continue
		}
		tenders = append(tenders, store.Tender{
			Method:    m.Code,
			Amount:    amount,
			Reference: formString(r, "ref_"+m.Code),
		})
	}
	if len(tenders) == 0 {
		s.fail(w, r, fmt.Errorf("checkout: %w: enter how much the customer paid", store.ErrConflict))
		return
	}

	result, err := s.store.Checkout(r.Context(), cart.ID, user.ID, shiftID, tenders)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.store.Audit(r.Context(), user.ID, "sale", "sale", result.Sale.ID,
		result.Sale.ReceiptNo+" for "+result.Sale.Total.String())

	data, err := s.cartData(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	data["Completed"] = result.Sale
	data["Change"] = result.Change
	data["Points"] = result.Points
	// The dialog is the primary swap, so the cart blocks travel out of band.
	data["OOB"] = true
	s.trigger(w, "pos:saleComplete", map[string]any{
		"receipt": result.Sale.ReceiptNo,
		"change":  result.Change.String(),
	})
	s.renderFragment(w, r, "register", "sale_complete", data)
}

// getLineEdit opens the price/discount dialog for one basket line.
func (s *Server) getLineEdit(w http.ResponseWriter, r *http.Request) {
	cart, err := s.store.CurrentCart(r.Context(), currentUser(r).ID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	itemID := pathID(r, "id")
	for _, item := range cart.Items {
		if item.ID == itemID {
			s.renderFragment(w, r, "register", "line_edit_modal", map[string]any{
				"Item": item,
				"Cart": cart,
			})
			return
		}
	}
	s.fail(w, r, fmt.Errorf("line: %w", store.ErrNotFound))
}

// getCartDiscount opens the whole-basket discount dialog.
func (s *Server) getCartDiscount(w http.ResponseWriter, r *http.Request) {
	cart, err := s.store.CurrentCart(r.Context(), currentUser(r).ID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.renderFragment(w, r, "register", "cart_discount_modal", map[string]any{"Cart": cart})
}

// getCartNote opens the sale-note dialog.
func (s *Server) getCartNote(w http.ResponseWriter, r *http.Request) {
	cart, err := s.store.CurrentCart(r.Context(), currentUser(r).ID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.renderFragment(w, r, "register", "note_modal", map[string]any{"Cart": cart})
}

// divertToModal sends a response to the dialog host instead of wherever the
// caller aimed it. The reselect matters as much as the retarget: the register
// controls inherit hx-select for the cart, and without overriding it htmx
// would look for cart markup in a dialog and swap nothing at all.
//
// Headers must be set before the body is written.
func (s *Server) divertToModal(w http.ResponseWriter) {
	w.Header().Set("HX-Retarget", "#modal-host")
	w.Header().Set("HX-Reswap", "innerHTML")
	w.Header().Set("HX-Reselect", "dialog.modal")
}

// closeModal tells the shell to dismiss whatever dialog is open.
func (s *Server) closeModal(w http.ResponseWriter) {
	s.trigger(w, "pos:closeModal", true)
}

// splitCode is a small helper used by templates that build per-method field
// names such as amount_cash.
func splitCode(prefix, code string) string { return prefix + strings.ToLower(code) }
