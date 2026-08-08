package server

import (
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/channyeintun/pos/internal/i18n"
	"github.com/channyeintun/pos/internal/models"
	"github.com/channyeintun/pos/internal/money"
	"github.com/channyeintun/pos/internal/store"
)

func (s *Server) settingsData(r *http.Request) (map[string]any, error) {
	rates, err := s.store.TaxRates(r.Context())
	if err != nil {
		return nil, err
	}
	methods, err := s.store.PaymentMethods(r.Context(), true)
	if err != nil {
		return nil, err
	}
	audit, err := s.store.AuditLog(r.Context(), 25)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"TaxRates":   rates,
		"Methods":    methods,
		"Audit":      audit,
		"SeedNeeded": s.store.SeedNeeded(r.Context()),
	}, nil
}

func (s *Server) getSettings(w http.ResponseWriter, r *http.Request) {
	data, err := s.settingsData(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	data["Title"] = s.tr(r).T("common.settings")
	data["Nav"] = "settings"
	s.renderPage(w, r, "settings", data)
}

func (s *Server) postSettings(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		s.fail(w, r, err)
		return
	}
	values := map[string]string{
		store.KeyStoreName:     formString(r, "store_name"),
		store.KeyStoreAddress:  formString(r, "store_address"),
		store.KeyStorePhone:    formString(r, "store_phone"),
		store.KeyStoreTaxID:    formString(r, "store_tax_id"),
		store.KeyCurrency:      formString(r, "currency_symbol"),
		store.KeyCurrencyCode:  formString(r, "currency_code"),
		store.KeyReceiptHeader: formString(r, "receipt_header"),
		store.KeyReceiptFooter: formString(r, "receipt_footer"),
		store.KeyReceiptPrefix: formString(r, "receipt_prefix"),
		store.KeyTaxInclusive:  strconv.FormatBool(formBool(r, "tax_inclusive")),
		store.KeyLowStockAlert: strconv.FormatBool(formBool(r, "low_stock_alert")),
		store.KeyRequireShift:  strconv.FormatBool(formBool(r, "require_shift")),
		store.KeyLoyaltyRate:   formString(r, "loyalty_points_per_unit"),
		store.KeyAgePromptAge:  formString(r, "default_min_age"),
		store.KeyLanguage:      formString(r, "language"),

		// Out-of-range values are clamped when they are read back, so a typo
		// here can slow the worksheet down but never break its arithmetic.
		store.KeyReplenishWindow: formString(r, "replenish_window_days"),
		store.KeyReplenishLead:   formString(r, "replenish_lead_days"),
		store.KeyReplenishCover:  formString(r, "replenish_cover_days"),
	}
	// An unrecognised tag would silently disable the store default, so pin it
	// to something we actually ship.
	if loc, ok := i18n.Parse(values[store.KeyLanguage]); ok {
		values[store.KeyLanguage] = string(loc)
	} else {
		values[store.KeyLanguage] = string(i18n.Default)
	}
	if values[store.KeyCurrency] == "" {
		values[store.KeyCurrency] = "$"
	}
	if values[store.KeyReceiptPrefix] == "" {
		values[store.KeyReceiptPrefix] = "R"
	}

	if err := s.store.SaveSettings(r.Context(), values); err != nil {
		s.fail(w, r, err)
		return
	}
	s.store.Audit(r.Context(), currentUser(r).ID, "settings updated", "settings", 0, "")
	s.toast(w, "success", s.tr(r).T("toast.settings_saved"))

	// Re-render the shell's store name alongside the form.
	data, err := s.settingsData(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.renderFragment(w, r, "settings", "settings_state", data)
}

func (s *Server) postTaxRate(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		s.fail(w, r, err)
		return
	}
	rate, err := money.ParseRate(formString(r, "rate"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	_, err = s.store.SaveTaxRate(r.Context(), models.TaxRate{
		ID:        formInt(r, "id"),
		Name:      formString(r, "name"),
		RateBP:    rate,
		IsDefault: formBool(r, "is_default"),
	})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.toast(w, "success", s.tr(r).T("toast.tax_rate_saved"))
	s.closeModal(w)
	s.renderSettingsState(w, r)
}

func (s *Server) postDeleteTaxRate(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		s.fail(w, r, err)
		return
	}
	if err := s.store.DeleteTaxRate(r.Context(), pathID(r, "id")); err != nil {
		s.fail(w, r, err)
		return
	}
	s.toast(w, "info", s.tr(r).T("toast.tax_rate_removed"))
	s.renderSettingsState(w, r)
}

func (s *Server) postPaymentMethod(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		s.fail(w, r, err)
		return
	}
	_, err := s.store.SavePaymentMethod(r.Context(), models.PaymentMethod{
		ID:        formInt(r, "id"),
		Code:      formString(r, "code"),
		Name:      formString(r, "name"),
		IsCash:    formBool(r, "is_cash"),
		SortOrder: int(formInt(r, "sort_order")),
		IsActive:  formBool(r, "is_active"),
	})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.toast(w, "success", s.tr(r).T("toast.payment_method_saved"))
	s.closeModal(w)
	s.renderSettingsState(w, r)
}

func (s *Server) postDeletePaymentMethod(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		s.fail(w, r, err)
		return
	}
	if err := s.store.DeletePaymentMethod(r.Context(), pathID(r, "id")); err != nil {
		s.fail(w, r, err)
		return
	}
	s.toast(w, "info", s.tr(r).T("toast.payment_method_removed"))
	s.renderSettingsState(w, r)
}

// postSeedDemo loads the starter catalogue into an empty store.
func (s *Server) postSeedDemo(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		s.fail(w, r, err)
		return
	}
	withHistory := formBool(r, "with_history")
	if err := s.store.SeedDemo(r.Context(), currentUser(r).ID, withHistory); err != nil {
		s.fail(w, r, err)
		return
	}
	s.toast(w, "success", s.tr(r).T("toast.starter_catalogue_loaded"))
	w.Header().Set("HX-Redirect", "/products")
	w.WriteHeader(http.StatusOK)
}

func (s *Server) renderSettingsState(w http.ResponseWriter, r *http.Request) {
	data, err := s.settingsData(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.renderFragment(w, r, "settings", "settings_state", data)
}

// --- staff ------------------------------------------------------------------

func (s *Server) staffData(r *http.Request) (map[string]any, error) {
	users, err := s.store.Users(r.Context(), true)
	if err != nil {
		return nil, err
	}
	return map[string]any{"Staff": users}, nil
}

func (s *Server) getStaff(w http.ResponseWriter, r *http.Request) {
	data, err := s.staffData(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	data["Title"] = s.tr(r).T("common.staff")
	data["Nav"] = "settings"
	s.renderPage(w, r, "staff", data)
}

func (s *Server) postStaff(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		s.fail(w, r, err)
		return
	}
	in := store.NewUser{
		Name:     formString(r, "name"),
		Username: formString(r, "username"),
		Role:     formString(r, "role"),
		Color:    formString(r, "color"),
		Password: r.PostFormValue("password"),
		PIN:      formString(r, "pin"),
		IsActive: formBool(r, "is_active"),
	}

	id := pathID(r, "id")
	if id == 0 {
		user, err := s.store.CreateUser(r.Context(), in)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		s.store.Audit(r.Context(), currentUser(r).ID, "staff created", "user", user.ID, user.Name)
		s.toast(w, "success", s.tr(r).T("toast.staff_added", user.Name))
	} else {
		if err := s.store.UpdateUser(r.Context(), id, in); err != nil {
			s.fail(w, r, err)
			return
		}
		s.store.Audit(r.Context(), currentUser(r).ID, "staff updated", "user", id, in.Name)
		s.toast(w, "success", s.tr(r).T("toast.staff_updated", in.Name))
	}
	s.closeModal(w)

	data, err := s.staffData(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.renderFragment(w, r, "staff", "staff_list", data)
}

func (s *Server) postStaffActive(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		s.fail(w, r, err)
		return
	}
	id := pathID(r, "id")
	active := formBool(r, "active")
	if err := s.store.SetUserActive(r.Context(), id, active); err != nil {
		s.fail(w, r, err)
		return
	}
	if active {
		s.toast(w, "success", s.tr(r).T("toast.account_reactivated"))
	} else {
		s.toast(w, "info", s.tr(r).T("toast.account_deactivated"))
	}
	data, err := s.staffData(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.renderFragment(w, r, "staff", "staff_list", data)
}

// --- customers --------------------------------------------------------------

func (s *Server) customerData(r *http.Request) (map[string]any, error) {
	customers, err := s.store.Customers(r.Context(), queryString(r, "q"), 200)
	if err != nil {
		return nil, err
	}
	return map[string]any{"Customers": customers, "Query": queryString(r, "q")}, nil
}

func (s *Server) getCustomers(w http.ResponseWriter, r *http.Request) {
	data, err := s.customerData(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if isHTMX(r) && r.Header.Get("HX-Trigger") == "customer-search" {
		s.renderFragment(w, r, "customers", "customer_list", data)
		return
	}
	data["Title"] = s.tr(r).T("customers.customers")
	data["Nav"] = "customers"
	s.renderPage(w, r, "customers", data)
}

func (s *Server) postCustomer(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		s.fail(w, r, err)
		return
	}
	customer := models.Customer{
		ID:       pathID(r, "id"),
		Name:     formString(r, "name"),
		Phone:    formString(r, "phone"),
		Email:    formString(r, "email"),
		Notes:    formString(r, "notes"),
		IsActive: true,
	}
	id, err := s.store.SaveCustomer(r.Context(), customer)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if delta := formInt(r, "points_delta"); delta != 0 {
		if err := s.store.AdjustPoints(r.Context(), id, delta); err != nil {
			s.fail(w, r, err)
			return
		}
	}
	s.toast(w, "success", s.tr(r).T("toast.customer_saved", customer.Name))
	s.closeModal(w)

	data, err := s.customerData(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.renderFragment(w, r, "customers", "customer_list", data)
}

func (s *Server) postDeleteCustomer(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		s.fail(w, r, err)
		return
	}
	if err := s.store.DeleteCustomer(r.Context(), pathID(r, "id")); err != nil {
		s.fail(w, r, err)
		return
	}
	s.toast(w, "info", s.tr(r).T("toast.customer_removed"))
	data, err := s.customerData(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.renderFragment(w, r, "customers", "customer_list", data)
}

// postLanguage switches the interface language for this browser only.
//
// It is a cookie rather than a user or store setting because the till, the
// office laptop, and the owner's phone can reasonably want different languages
// against the same shop — and because a cashier changing it mid-shift should
// not rewrite configuration for everyone.
func (s *Server) postLanguage(w http.ResponseWriter, r *http.Request) {
	loc, ok := i18n.Parse(r.PathValue("locale"))
	if !ok {
		http.Error(w, s.tr(r).T("error.unknown_language"), http.StatusBadRequest)
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name:     i18n.CookieName,
		Value:    string(loc),
		Path:     "/",
		HttpOnly: false, // read by the client only to mark the active choice
		Secure:   s.cfg.SecureCookies,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   int((365 * 24 * time.Hour).Seconds()),
	})
	// A language change rewrites every string on the page, so reload rather
	// than trying to swap fragments into a shell still in the old language.
	back := r.Header.Get("HX-Current-URL")
	if back == "" {
		back = r.Referer()
	}
	if u, err := url.Parse(back); err == nil && u.Path != "" {
		back = u.Path
		if u.RawQuery != "" {
			back += "?" + u.RawQuery
		}
	}
	// A backslash survives path parsing but browsers resolve "/\\evil.com" as an
	// authority, so it is a redirect off-site wearing a relative path's clothes.
	// CSRF and SameSite already gate this endpoint; that is a reason to keep the
	// check cheap, not a reason to skip it.
	if !strings.HasPrefix(back, "/") || strings.HasPrefix(back, "//") ||
		strings.ContainsAny(back, "\\\r\n") {
		back = "/"
	}
	if isHTMX(r) {
		w.Header().Set("HX-Redirect", back)
		w.WriteHeader(http.StatusNoContent)
		return
	}
	http.Redirect(w, r, back, http.StatusSeeOther)
}
