package server

import (
	"net/http"
	"strconv"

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
	data["Title"] = "Settings"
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
	s.toast(w, "success", "Settings saved")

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
	s.toast(w, "success", "Tax rate saved")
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
	s.toast(w, "info", "Tax rate removed")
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
	s.toast(w, "success", "Payment method saved")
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
	s.toast(w, "info", "Payment method removed")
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
	s.toast(w, "success", "Starter catalogue loaded")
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
	data["Title"] = "Staff"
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
		s.toast(w, "success", user.Name+" added")
	} else {
		if err := s.store.UpdateUser(r.Context(), id, in); err != nil {
			s.fail(w, r, err)
			return
		}
		s.store.Audit(r.Context(), currentUser(r).ID, "staff updated", "user", id, in.Name)
		s.toast(w, "success", in.Name+" updated")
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
		s.toast(w, "success", "Account reactivated")
	} else {
		s.toast(w, "info", "Account deactivated")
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
	data["Title"] = "Customers"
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
	s.toast(w, "success", customer.Name+" saved")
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
	s.toast(w, "info", "Customer removed")
	data, err := s.customerData(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.renderFragment(w, r, "customers", "customer_list", data)
}
