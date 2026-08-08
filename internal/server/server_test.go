package server

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/channyeintun/pos/internal/config"
	"github.com/channyeintun/pos/internal/database"
	"github.com/channyeintun/pos/internal/models"
	"github.com/channyeintun/pos/internal/pricing"
	"github.com/channyeintun/pos/internal/render"
	"github.com/channyeintun/pos/internal/store"
	"github.com/channyeintun/pos/web"
)

// A template that compiles can still blow up on the first request that renders
// it — a field that moved, a partial handed the wrong shape, a method that no
// longer exists. Compiling is a build check; this is the one that finds those.

type harness struct {
	server  *Server
	store   *store.Store
	handler http.Handler
	session string
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	ctx := context.Background()

	db, err := database.Open(ctx, filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("open database: %v", err)
	}
	t.Cleanup(func() { db.Close() })
	store.InvalidateSettings()
	t.Cleanup(store.InvalidateSettings)

	st := store.New(db)
	admin, err := st.CreateUser(ctx, store.NewUser{
		Name: "Ann Owner", Username: "ann", Role: models.RoleAdmin,
		Password: "correct horse", PIN: "4242", IsActive: true,
	})
	if err != nil {
		t.Fatalf("create admin: %v", err)
	}
	// Real data, so the pages have something to render: a full catalogue, a
	// month of sales, stock movements, and open purchase orders.
	if err := st.SeedDemo(ctx, admin.ID, true); err != nil {
		t.Fatalf("seed: %v", err)
	}
	token, err := st.CreateSession(ctx, admin.ID, time.Hour)
	if err != nil {
		t.Fatalf("session: %v", err)
	}

	tmpl, err := web.Templates(false)
	if err != nil {
		t.Fatalf("templates: %v", err)
	}
	renderer, err := render.New(tmpl, false)
	if err != nil {
		t.Fatalf("renderer: %v", err)
	}
	assets, err := web.Assets(false)
	if err != nil {
		t.Fatalf("assets: %v", err)
	}

	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	srv := New(config.Config{SessionTTL: time.Hour}, st, renderer, assets, log)
	return &harness{server: srv, store: st, handler: srv.Handler(), session: token}
}

// get issues an authenticated GET and returns the response.
func (h *harness) get(t *testing.T, target string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(http.MethodGet, target, nil)
	r.AddCookie(&http.Cookie{Name: sessionCookie, Value: h.session})
	w := httptest.NewRecorder()
	h.handler.ServeHTTP(w, r)
	return w
}

// post issues an authenticated form POST, carrying the CSRF token both ways.
func (h *harness) post(t *testing.T, target string, form url.Values) *httptest.ResponseRecorder {
	t.Helper()
	csrf := randomToken()
	if form == nil {
		form = url.Values{}
	}
	form.Set("_csrf", csrf)

	r := httptest.NewRequest(http.MethodPost, target, strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Header.Set("HX-Request", "true")
	r.AddCookie(&http.Cookie{Name: sessionCookie, Value: h.session})
	r.AddCookie(&http.Cookie{Name: csrfCookie, Value: csrf})
	w := httptest.NewRecorder()
	h.handler.ServeHTTP(w, r)
	return w
}

// Every page the shop can navigate to renders, in both shipped languages.
func TestEveryPageRenders(t *testing.T) {
	h := newHarness(t)

	paths := []string{
		"/", "/register", "/register/held", "/register/pay",
		"/sales", "/shifts", "/customers",
		"/products", "/categories", "/suppliers",
		"/inventory", "/inventory/movements",
		"/purchasing", "/purchasing/replenishment", "/purchasing/replenishment/rows",
		"/purchasing/new", "/purchasing/new/lines",
		"/promotions", "/promotions/new",
		"/reports", "/accounting", "/expenses", "/payables",
		"/settings", "/staff",
	}
	for _, path := range paths {
		for _, lang := range []string{"en", "my"} {
			t.Run(path+" ["+lang+"]", func(t *testing.T) {
				r := httptest.NewRequest(http.MethodGet, path, nil)
				r.AddCookie(&http.Cookie{Name: sessionCookie, Value: h.session})
				r.AddCookie(&http.Cookie{Name: "pos_lang", Value: lang})
				w := httptest.NewRecorder()
				h.handler.ServeHTTP(w, r)

				if w.Code != http.StatusOK {
					t.Fatalf("status %d\n%s", w.Code, truncate(w.Body.String()))
				}
				// A render failure is reported as a 500 with the error in the
				// body, but a partial write can slip through as a 200 too.
				if body := w.Body.String(); strings.Contains(body, "Template error") {
					t.Fatalf("template error: %s", truncate(body))
				}
			})
		}
	}
}

// The pages that need a record to exist first.
func TestDetailPagesRender(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()

	products, err := h.store.Products(ctx, store.ProductFilter{Limit: 1})
	if err != nil || len(products) == 0 {
		t.Fatalf("no seeded products: %v", err)
	}
	sales, err := h.store.Sales(ctx, store.SaleFilter{Limit: 1})
	if err != nil || len(sales) == 0 {
		t.Fatalf("no seeded sales: %v", err)
	}

	// A promotion on the first product, so the promoted paths render too.
	if _, err := h.store.SavePromotion(ctx, models.Promotion{Promotion: pricing.Promotion{
		Name: "Test offer", Kind: pricing.Bundle, Scope: pricing.ScopeProduct,
		ProductID: products[0].ID, BundleQty: 2, BundlePrice: products[0].Price + 1,
		IsActive: true,
	}}); err != nil {
		t.Fatalf("promotion: %v", err)
	}

	orders, err := h.store.PurchaseOrders(ctx, "", 1)
	if err != nil {
		t.Fatalf("purchase orders: %v", err)
	}

	paths := []string{
		"/products/" + itoa(products[0].ID),
		"/products/" + itoa(products[0].ID) + "/edit",
		"/sales/" + itoa(sales[0].ID),
		"/sales/" + itoa(sales[0].ID) + "/receipt",
		"/register/search?q=a",
		"/register/grid",
	}
	if len(orders) > 0 {
		paths = append(paths, "/purchasing/"+itoa(orders[0].ID))
	}
	for _, path := range paths {
		w := h.get(t, path)
		if w.Code != http.StatusOK {
			t.Errorf("GET %s: status %d\n%s", path, w.Code, truncate(w.Body.String()))
			continue
		}
		if strings.Contains(w.Body.String(), "Template error") {
			t.Errorf("GET %s: template error\n%s", path, truncate(w.Body.String()))
		}
	}
}

// The reorder worksheet's whole purpose, end to end: tick the lines, get one
// purchase order per supplier.
func TestReplenishmentPageRaisesOrdersBySupplier(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()

	plan, err := h.store.Replenishment(ctx, store.ReplenishFilter{})
	if err != nil {
		t.Fatalf("replenishment: %v", err)
	}
	var chosen []store.ReplenishRow
	for _, row := range plan.Rows {
		if row.HasSupplier() {
			chosen = append(chosen, row)
		}
		if len(chosen) == 4 {
			break
		}
	}
	if len(chosen) < 2 {
		t.Skipf("the seeded shop has only %d reorderable lines", len(chosen))
	}

	before, _ := h.store.PurchaseOrders(ctx, "", 200)
	form := url.Values{}
	for _, row := range chosen {
		form.Add("product_id", itoa(row.Product.ID))
		form.Add("qty", "6")
		form.Add("unit_cost", row.UnitCost.Plain())
		form.Add("selected", itoa(row.Product.ID))
	}
	// One line is deliberately left unticked, and must not be ordered.
	form["selected"] = form["selected"][:len(form["selected"])-1]

	w := h.post(t, "/purchasing/replenishment", form)
	if w.Code != http.StatusOK {
		t.Fatalf("status %d: %s", w.Code, truncate(w.Body.String()))
	}

	after, _ := h.store.PurchaseOrders(ctx, "", 200)
	raised := after[:len(after)-len(before)]
	if len(raised) == 0 {
		t.Fatal("no purchase orders were raised")
	}

	wantSuppliers := map[int64]bool{}
	ordered := map[int64]bool{}
	for _, row := range chosen[:len(chosen)-1] {
		wantSuppliers[row.SupplierID] = true
	}
	seen := map[int64]bool{}
	for _, po := range raised {
		if seen[po.SupplierID] {
			t.Errorf("supplier %d got two orders instead of one", po.SupplierID)
		}
		seen[po.SupplierID] = true
		full, err := h.store.PurchaseOrder(ctx, po.ID)
		if err != nil {
			t.Fatalf("load order: %v", err)
		}
		for _, item := range full.Items {
			ordered[item.ProductID] = true
		}
	}
	if len(seen) != len(wantSuppliers) {
		t.Errorf("raised orders for %d suppliers, want %d", len(seen), len(wantSuppliers))
	}
	if skipped := chosen[len(chosen)-1]; ordered[skipped.Product.ID] {
		t.Errorf("%s was ordered even though its line was not ticked", skipped.Product.Name)
	}
}

// Creating an offer from the backoffice changes what the register charges.
func TestPromotionCreatedInBackofficeReachesTheTill(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()

	products, err := h.store.Products(ctx, store.ProductFilter{Limit: 1})
	if err != nil || len(products) == 0 {
		t.Fatalf("no seeded products: %v", err)
	}
	product := products[0]
	half := product.Price / 2

	w := h.post(t, "/promotions", url.Values{
		"name":       {"Half price test"},
		"kind":       {pricing.SalePrice},
		"scope":      {pricing.ScopeProduct},
		"product_id": {itoa(product.ID)},
		"price":      {half.Plain()},
		"is_active":  {"1"},
	})
	if w.Code != http.StatusOK {
		t.Fatalf("create promotion: status %d\n%s", w.Code, truncate(w.Body.String()))
	}

	priced, err := h.store.Product(ctx, product.ID)
	if err != nil {
		t.Fatalf("reload product: %v", err)
	}
	if priced.SellPrice() != half || priced.Price != product.Price {
		t.Errorf("sell %s list %s, want %s charged against an unchanged list of %s",
			priced.SellPrice(), priced.Price, half, product.Price)
	}

	// And the register shows it.
	body := h.get(t, "/register/search?q="+url.QueryEscape(product.Name)).Body.String()
	if !strings.Contains(body, "Half price test") && !strings.Contains(body, half.String()) {
		t.Errorf("the register does not show the offer:\n%s", truncate(body))
	}
}

func itoa(v int64) string {
	digits := ""
	if v == 0 {
		return "0"
	}
	for v > 0 {
		digits = string(rune('0'+v%10)) + digits
		v /= 10
	}
	return digits
}

// truncate keeps a failure message readable when the body is a whole page.
func truncate(s string) string {
	if len(s) <= 1200 {
		return s
	}
	return s[:1200] + "…"
}
