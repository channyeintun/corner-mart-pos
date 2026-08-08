// Package server wires the HTTP routes, middleware, and handlers together.
package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"io/fs"
	"log/slog"
	"mime"
	"net/http"
	"strconv"
	"time"

	"github.com/channyeintun/pos/internal/assistant"
	"github.com/channyeintun/pos/internal/config"
	"github.com/channyeintun/pos/internal/render"
	"github.com/channyeintun/pos/internal/store"
)

// Server holds everything the handlers need.
type Server struct {
	cfg      config.Config
	store    *store.Store
	render   *render.Renderer
	log      *slog.Logger
	assets   fs.FS
	assetVer string
	mux      *http.ServeMux

	// assistant is nil unless the shop pointed the till at a local model. Every
	// use is guarded, so a shop without one runs exactly as it did before.
	assistant      assistant.Engine
	assistantTools *assistant.Toolset
}

// New builds a server and registers every route.
func New(cfg config.Config, st *store.Store, r *render.Renderer, assets fs.FS, log *slog.Logger) *Server {
	s := &Server{
		cfg:      cfg,
		store:    st,
		render:   r,
		log:      log,
		assets:   assets,
		assetVer: fingerprint(assets),
		mux:      http.NewServeMux(),
	}
	if engine := buildAssistant(cfg, log); engine != nil {
		s.assistant = engine
		// The store is passed as a read-only interface. That narrowing is the
		// control: the model is handed no way to write, so no prompt can talk
		// it into moving money.
		s.assistantTools = assistant.ShopTools(st, time.Now)
	}
	s.routes()
	return s
}

// fingerprint hashes the asset tree. Templates append it to every asset URL,
// which is what makes the immutable cache header safe: change a stylesheet and
// its URL changes with it.
func fingerprint(assets fs.FS) string {
	h := sha256.New()
	err := fs.WalkDir(assets, ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		f, err := assets.Open(path)
		if err != nil {
			return err
		}
		defer f.Close()
		io.WriteString(h, path)
		_, err = io.Copy(h, f)
		return err
	})
	if err != nil {
		// A fingerprint we cannot compute must not be cacheable.
		return strconv.FormatInt(time.Now().UnixNano(), 36)
	}
	return hex.EncodeToString(h.Sum(nil))[:12]
}

// Handler returns the fully wrapped HTTP handler.
func (s *Server) Handler() http.Handler {
	return s.recoverer(s.logger(s.securityHeaders(s.mux)))
}

// routes registers every endpoint. Go's ServeMux patterns carry the method, so
// the table below is the complete API surface at a glance.
func (s *Server) routes() {
	// Static assets are content-addressed by build time and cached hard.
	s.mux.Handle("GET /static/", http.StripPrefix("/static/", s.staticHandler()))

	// --- public ---
	s.mux.HandleFunc("GET /login", s.public(s.getLogin))
	s.mux.HandleFunc("POST /login", s.public(s.postLogin))
	s.mux.HandleFunc("POST /login/pin", s.public(s.postLoginPIN))
	s.mux.HandleFunc("POST /logout", s.protect(s.postLogout))
	s.mux.HandleFunc("GET /healthz", s.getHealth)

	// --- home ---
	s.mux.HandleFunc("GET /{$}", s.protect(s.getDashboard))
	s.mux.HandleFunc("GET /dashboard/live", s.protect(s.getDashboardLive))

	// --- register ---
	s.mux.HandleFunc("GET /register", s.protect(s.getRegister))
	s.mux.HandleFunc("GET /register/search", s.protect(s.getRegisterSearch))
	s.mux.HandleFunc("GET /register/grid", s.protect(s.getRegisterGrid))
	s.mux.HandleFunc("POST /register/scan", s.protect(s.postScan))
	s.mux.HandleFunc("POST /register/add", s.protect(s.postAddToCart))
	s.mux.HandleFunc("GET /register/line/{id}/edit", s.protect(s.getLineEdit))
	s.mux.HandleFunc("GET /register/discount", s.protect(s.getCartDiscount))
	s.mux.HandleFunc("GET /register/note", s.protect(s.getCartNote))
	s.mux.HandleFunc("POST /register/line/{id}/qty", s.protect(s.postLineQty))
	s.mux.HandleFunc("POST /register/line/{id}/price", s.protect(s.postLinePrice))
	s.mux.HandleFunc("POST /register/line/{id}/discount", s.protect(s.postLineDiscount))
	s.mux.HandleFunc("POST /register/line/{id}/remove", s.protect(s.postLineRemove))
	s.mux.HandleFunc("POST /register/discount", s.protect(s.postCartDiscount))
	s.mux.HandleFunc("POST /register/customer", s.protect(s.postCartCustomer))
	s.mux.HandleFunc("POST /register/note", s.protect(s.postCartNote))
	s.mux.HandleFunc("POST /register/clear", s.protect(s.postCartClear))
	s.mux.HandleFunc("POST /register/hold", s.protect(s.postCartHold))
	s.mux.HandleFunc("GET /register/held", s.protect(s.getHeldSales))
	s.mux.HandleFunc("POST /register/held/{id}/resume", s.protect(s.postResumeHeld))
	s.mux.HandleFunc("POST /register/held/{id}/delete", s.protect(s.postDeleteHeld))
	s.mux.HandleFunc("GET /register/pay", s.protect(s.getPayment))
	s.mux.HandleFunc("POST /register/pay", s.protect(s.postCheckout))
	s.mux.HandleFunc("GET /register/customers", s.protect(s.getCustomerLookup))

	// --- shifts ---
	s.mux.HandleFunc("GET /shifts", s.protect(s.getShifts))
	s.mux.HandleFunc("GET /shifts/open", s.protect(s.getOpenShiftForm))
	s.mux.HandleFunc("POST /shifts/open", s.protect(s.postOpenShift))
	s.mux.HandleFunc("GET /shifts/{id}", s.protect(s.getShift))
	s.mux.HandleFunc("GET /shifts/{id}/close", s.protect(s.getCloseShiftForm))
	s.mux.HandleFunc("POST /shifts/{id}/close", s.protect(s.postCloseShift))
	s.mux.HandleFunc("GET /shifts/{id}/cash", s.protect(s.getCashForm))
	s.mux.HandleFunc("POST /shifts/{id}/cash", s.protect(s.postCashMovement))

	// --- sales history ---
	s.mux.HandleFunc("GET /sales", s.protect(s.getSales))
	s.mux.HandleFunc("GET /sales/rows", s.protect(s.getSalesRows))
	s.mux.HandleFunc("GET /sales/{id}", s.protect(s.getSale))
	s.mux.HandleFunc("GET /sales/{id}/receipt", s.protect(s.getReceipt))
	s.mux.HandleFunc("POST /sales/{id}/void", s.manager(s.postVoidSale))
	s.mux.HandleFunc("GET /sales/{id}/refund", s.protect(s.getRefundForm))
	s.mux.HandleFunc("POST /sales/{id}/refund", s.protect(s.postRefund))

	// --- catalogue ---
	s.mux.HandleFunc("GET /products", s.protect(s.getProducts))
	s.mux.HandleFunc("GET /products/rows", s.protect(s.getProductRows))
	s.mux.HandleFunc("GET /products/new", s.manager(s.getProductForm))
	s.mux.HandleFunc("POST /products", s.manager(s.postProduct))
	s.mux.HandleFunc("GET /products/{id}", s.protect(s.getProduct))
	s.mux.HandleFunc("GET /products/{id}/edit", s.manager(s.getProductForm))
	s.mux.HandleFunc("POST /products/{id}", s.manager(s.postProduct))
	s.mux.HandleFunc("POST /products/{id}/archive", s.manager(s.postArchiveProduct))
	s.mux.HandleFunc("POST /products/{id}/favorite", s.protect(s.postToggleFavorite))
	s.mux.HandleFunc("POST /products/{id}/barcodes", s.manager(s.postAddBarcode))
	s.mux.HandleFunc("GET /products/{id}/image", s.protect(s.getProductImage))
	s.mux.HandleFunc("POST /products/{id}/image", s.manager(s.postProductImage))
	s.mux.HandleFunc("POST /products/{id}/image/delete", s.manager(s.postDeleteProductImage))
	s.mux.HandleFunc("POST /barcodes/{id}/delete", s.manager(s.postDeleteBarcode))

	s.mux.HandleFunc("GET /categories", s.manager(s.getCategories))
	s.mux.HandleFunc("POST /categories", s.manager(s.postCategory))
	s.mux.HandleFunc("POST /categories/{id}", s.manager(s.postCategory))
	s.mux.HandleFunc("POST /categories/{id}/delete", s.manager(s.postDeleteCategory))

	s.mux.HandleFunc("GET /suppliers", s.manager(s.getSuppliers))
	s.mux.HandleFunc("POST /suppliers", s.manager(s.postSupplier))
	s.mux.HandleFunc("POST /suppliers/{id}", s.manager(s.postSupplier))
	s.mux.HandleFunc("POST /suppliers/{id}/delete", s.manager(s.postDeleteSupplier))

	// --- inventory ---
	s.mux.HandleFunc("GET /inventory", s.protect(s.getInventory))
	s.mux.HandleFunc("GET /inventory/rows", s.protect(s.getInventoryRows))
	s.mux.HandleFunc("GET /inventory/adjust", s.protect(s.getAdjustForm))
	s.mux.HandleFunc("POST /inventory/adjust", s.protect(s.postAdjustStock))
	s.mux.HandleFunc("POST /inventory/count", s.protect(s.postCountStock))
	s.mux.HandleFunc("GET /inventory/movements", s.protect(s.getMovements))

	s.mux.HandleFunc("GET /purchasing", s.manager(s.getPurchasing))
	s.mux.HandleFunc("GET /purchasing/new", s.manager(s.getNewPurchaseOrder))
	s.mux.HandleFunc("GET /purchasing/new/lines", s.manager(s.getPurchaseOrderLines))
	// Registered before /purchasing/{id} would match it: Go's mux prefers the
	// more specific pattern, but stating the order keeps it obvious.
	s.mux.HandleFunc("GET /purchasing/replenishment", s.manager(s.getReplenishment))
	s.mux.HandleFunc("GET /purchasing/replenishment/rows", s.manager(s.getReplenishmentRows))
	s.mux.HandleFunc("POST /purchasing/replenishment", s.manager(s.postReplenishmentOrders))
	s.mux.HandleFunc("POST /purchasing", s.manager(s.postPurchaseOrder))
	s.mux.HandleFunc("GET /purchasing/{id}", s.manager(s.getPurchaseOrder))
	s.mux.HandleFunc("POST /purchasing/{id}/receive", s.manager(s.postReceivePurchaseOrder))
	s.mux.HandleFunc("POST /purchasing/{id}/cancel", s.manager(s.postCancelPurchaseOrder))
	s.mux.HandleFunc("POST /purchasing/{id}/close", s.manager(s.postClosePurchaseOrder))

	// --- pricing and promotions ---
	s.mux.HandleFunc("GET /promotions", s.manager(s.getPromotions))
	s.mux.HandleFunc("GET /promotions/new", s.manager(s.getPromotionForm))
	s.mux.HandleFunc("POST /promotions", s.manager(s.postPromotion))
	s.mux.HandleFunc("GET /promotions/{id}/edit", s.manager(s.getPromotionForm))
	s.mux.HandleFunc("POST /promotions/{id}", s.manager(s.postPromotion))
	s.mux.HandleFunc("POST /promotions/{id}/active", s.manager(s.postPromotionActive))
	s.mux.HandleFunc("POST /promotions/{id}/delete", s.manager(s.postDeletePromotion))

	// --- accounting ---
	s.mux.HandleFunc("GET /accounting", s.manager(s.getAccounting))
	s.mux.HandleFunc("GET /accounting/body", s.manager(s.getAccountingBody))
	s.mux.HandleFunc("GET /accounting/export", s.manager(s.getAccountingExport))
	s.mux.HandleFunc("POST /accounting/accounts", s.admin(s.postAccount))
	s.mux.HandleFunc("POST /accounting/accounts/{id}", s.admin(s.postAccount))
	s.mux.HandleFunc("POST /accounting/accounts/{id}/delete", s.admin(s.postDeleteAccount))
	s.mux.HandleFunc("POST /accounting/periods/close", s.admin(s.postClosePeriod))
	s.mux.HandleFunc("POST /accounting/periods/{id}/reopen", s.admin(s.postReopenPeriod))

	s.mux.HandleFunc("GET /expenses", s.manager(s.getExpenses))
	s.mux.HandleFunc("POST /expenses", s.manager(s.postExpense))

	s.mux.HandleFunc("GET /payables", s.manager(s.getPayables))
	s.mux.HandleFunc("POST /payables", s.manager(s.postSupplierInvoice))
	s.mux.HandleFunc("GET /payables/{id}/pay", s.manager(s.getPayInvoiceForm))
	s.mux.HandleFunc("POST /payables/{id}/pay", s.manager(s.postPayInvoice))
	s.mux.HandleFunc("POST /payables/{id}/cancel", s.manager(s.postCancelInvoice))

	// --- reports ---
	s.mux.HandleFunc("GET /reports", s.manager(s.getReports))
	s.mux.HandleFunc("GET /reports/data", s.manager(s.getReportData))
	s.mux.HandleFunc("GET /reports/export", s.manager(s.getReportExport))

	// --- customers ---
	s.mux.HandleFunc("GET /customers", s.protect(s.getCustomers))
	s.mux.HandleFunc("POST /customers", s.protect(s.postCustomer))
	s.mux.HandleFunc("POST /customers/{id}", s.protect(s.postCustomer))
	s.mux.HandleFunc("POST /customers/{id}/delete", s.manager(s.postDeleteCustomer))

	// --- settings ---
	s.mux.HandleFunc("GET /settings", s.manager(s.getSettings))
	s.mux.HandleFunc("POST /settings", s.manager(s.postSettings))
	s.mux.HandleFunc("POST /settings/tax", s.manager(s.postTaxRate))
	s.mux.HandleFunc("POST /settings/tax/{id}/delete", s.manager(s.postDeleteTaxRate))
	s.mux.HandleFunc("POST /settings/payment", s.manager(s.postPaymentMethod))
	s.mux.HandleFunc("POST /settings/payment/{id}/delete", s.manager(s.postDeletePaymentMethod))
	s.mux.HandleFunc("POST /settings/seed", s.admin(s.postSeedDemo))
	s.mux.HandleFunc("POST /language/{locale}", s.protect(s.postLanguage))

	// --- assistant ---
	// Manager and above: the tools report margins, takings and what is owed.
	if s.assistant != nil {
		s.mux.HandleFunc("GET /assistant", s.manager(s.getAssistant))
		s.mux.HandleFunc("POST /assistant/ask", s.manager(s.postAssistantAsk))
	}

	s.mux.HandleFunc("GET /staff", s.admin(s.getStaff))
	s.mux.HandleFunc("POST /staff", s.admin(s.postStaff))
	s.mux.HandleFunc("POST /staff/{id}", s.admin(s.postStaff))
	s.mux.HandleFunc("POST /staff/{id}/active", s.admin(s.postStaffActive))
}

// Start runs the HTTP server until the context is cancelled.
func (s *Server) Start(ctx context.Context) error {
	srv := &http.Server{
		Addr:              s.cfg.Addr,
		Handler:           s.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       90 * time.Second,
	}

	go s.housekeeping(ctx)

	errCh := make(chan error, 1)
	go func() {
		s.log.Info("pos is running", "addr", s.cfg.Addr, "db", s.cfg.DatabasePath)
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			errCh <- err
		}
	}()

	select {
	case err := <-errCh:
		return err
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), s.cfg.ShutdownTimeout)
		defer cancel()
		s.log.Info("shutting down")
		return srv.Shutdown(shutdownCtx)
	}
}

// housekeeping clears expired sessions periodically.
func (s *Server) housekeeping(ctx context.Context) {
	ticker := time.NewTicker(time.Hour)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := s.store.PurgeSessions(ctx); err != nil {
				s.log.Warn("purge sessions", "error", err)
			}
		}
	}
}

// Go's built-in MIME table has no entry for woff2, and whether the host's
// mime.types does is not something a single-binary deployment should depend on.
// A font served as application/octet-stream is refused by the browser.
func init() {
	if err := mime.AddExtensionType(".woff2", "font/woff2"); err != nil {
		panic(err)
	}
}

// staticHandler serves embedded assets with long-lived caching, since every
// asset URL carries a build fingerprint.
func (s *Server) staticHandler() http.Handler {
	fileServer := http.FileServer(http.FS(s.assets))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.cfg.Dev {
			w.Header().Set("Cache-Control", "no-store")
		} else {
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		}
		fileServer.ServeHTTP(w, r)
	})
}

func (s *Server) getHealth(w http.ResponseWriter, r *http.Request) {
	if err := s.store.DB().PingContext(r.Context()); err != nil {
		http.Error(w, "database unavailable", http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Write([]byte(`{"status":"ok"}`))
}
