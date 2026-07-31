package server

import (
	"net/http"

	"github.com/channyeintun/pos/internal/store"
)

const salesPageSize = 30

func (s *Server) saleFilterFrom(r *http.Request) store.SaleFilter {
	page := int(queryInt(r, "page"))
	if page < 1 {
		page = 1
	}
	from, to, _, _ := dateRange(r, s.tr(r))
	filter := store.SaleFilter{
		Search: queryString(r, "q"),
		Status: queryString(r, "status"),
		UserID: queryInt(r, "user"),
		Limit:  salesPageSize,
		Offset: (page - 1) * salesPageSize,
	}
	if queryString(r, "period") != "all" {
		filter.From = &from
		filter.To = &to
	}
	return filter
}

func (s *Server) salesData(r *http.Request) (map[string]any, error) {
	filter := s.saleFilterFrom(r)
	sales, err := s.store.Sales(r.Context(), filter)
	if err != nil {
		return nil, err
	}
	total, err := s.store.CountSales(r.Context(), filter)
	if err != nil {
		return nil, err
	}
	staff, err := s.store.Users(r.Context(), true)
	if err != nil {
		return nil, err
	}
	from, to, label, period := dateRange(r, s.tr(r))
	totals, err := s.store.PeriodTotals(r.Context(), from, to)
	if err != nil {
		return nil, err
	}

	page := filter.Offset/salesPageSize + 1
	pages := (total + salesPageSize - 1) / salesPageSize
	return map[string]any{
		"Sales":       sales,
		"Total":       total,
		"Page":        page,
		"Pages":       pages,
		"HasPrev":     page > 1,
		"HasNext":     page < pages,
		"Staff":       staff,
		"Filter":      filter,
		"Totals":      totals,
		"RangeLabel":  label,
		"Period":      period,
		"StatusValue": queryString(r, "status"),
	}, nil
}

func (s *Server) getSales(w http.ResponseWriter, r *http.Request) {
	data, err := s.salesData(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	data["Title"] = s.tr(r).T("common.sales")
	data["Nav"] = "sales"
	s.renderPage(w, r, "sales", data)
}

func (s *Server) getSalesRows(w http.ResponseWriter, r *http.Request) {
	data, err := s.salesData(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.renderFragment(w, r, "sales", "sale_results", data)
}

func (s *Server) getSale(w http.ResponseWriter, r *http.Request) {
	sale, err := s.store.Sale(r.Context(), pathID(r, "id"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.renderFragment(w, r, "sales", "sale_modal", map[string]any{"Sale": sale})
}

// getReceipt renders the print-ready receipt on its own minimal page.
func (s *Server) getReceipt(w http.ResponseWriter, r *http.Request) {
	sale, err := s.store.Sale(r.Context(), pathID(r, "id"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	settings, err := s.store.Settings(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	data := map[string]any{
		"Title":     s.tr(r).T("title.receipt", sale.ReceiptNo),
		"Sale":      sale,
		"Settings":  settings,
		"User":      currentUser(r),
		"CSRF":      csrfToken(r),
		"AutoPrint": queryString(r, "print") == "1",
	}
	if err := s.render.Page(w, http.StatusOK, "receipt", data); err != nil {
		s.log.Error("render receipt", "error", err)
		http.Error(w, "Template error", http.StatusInternalServerError)
	}
}

func (s *Server) postVoidSale(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		s.fail(w, r, err)
		return
	}
	saleID := pathID(r, "id")
	user := currentUser(r)
	if err := s.store.VoidSale(r.Context(), saleID, user.ID, formString(r, "reason")); err != nil {
		s.fail(w, r, err)
		return
	}
	sale, err := s.store.Sale(r.Context(), saleID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.store.Audit(r.Context(), user.ID, "sale voided", "sale", saleID, sale.ReceiptNo+": "+formString(r, "reason"))
	s.toast(w, "success", s.tr(r).T("toast.sale_voided", sale.ReceiptNo))
	s.closeModal(w)

	data, err := s.salesData(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.renderFragment(w, r, "sales", "sale_results", data)
}

func (s *Server) getRefundForm(w http.ResponseWriter, r *http.Request) {
	sale, err := s.store.Sale(r.Context(), pathID(r, "id"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	methods, err := s.store.PaymentMethods(r.Context(), false)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.renderFragment(w, r, "sales", "refund_modal", map[string]any{
		"Sale":    sale,
		"Methods": methods,
	})
}

func (s *Server) postRefund(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		s.fail(w, r, err)
		return
	}
	saleID := pathID(r, "id")
	user := currentUser(r)
	shiftID, _ := s.requireShift(r, user)

	var lines []store.RefundLine
	for i, raw := range r.PostForm["item_id"] {
		itemID, _ := parseInt(raw)
		qty := formIndexFloat(r, "refund_qty", i)
		if itemID == 0 || qty <= 0 {
			continue
		}
		lines = append(lines, store.RefundLine{SaleItemID: itemID, Qty: qty})
	}

	method := formString(r, "method")
	if method == "" {
		method = "cash"
	}
	refund, err := s.store.RefundSale(r.Context(), saleID, user.ID, shiftID, lines,
		method, formString(r, "reason"), formBool(r, "restock"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.store.Audit(r.Context(), user.ID, "refund", "sale", saleID,
		refund.ReceiptNo+" refunded "+refund.Total.String())
	s.toast(w, "success", s.tr(r).T("toast.refunded", refund.Total.String(), refund.ReceiptNo))
	s.closeModal(w)

	data, err := s.salesData(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.renderFragment(w, r, "sales", "sale_results", data)
}

// --- shifts -----------------------------------------------------------------

func (s *Server) getShifts(w http.ResponseWriter, r *http.Request) {
	shifts, err := s.store.Shifts(r.Context(), 40)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	data := map[string]any{
		"Title":  s.tr(r).T("shifts.shifts"),
		"Nav":    "shifts",
		"Shifts": shifts,
	}
	if current, err := s.store.OpenShiftFor(r.Context(), currentUser(r).ID); err == nil {
		data["Current"] = &current
		movements, err := s.store.CashMovements(r.Context(), current.ID)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		data["Movements"] = movements
	}
	s.renderPage(w, r, "shifts", data)
}

// getOpenShiftForm asks for the opening float.
func (s *Server) getOpenShiftForm(w http.ResponseWriter, r *http.Request) {
	s.renderFragment(w, r, "shifts", "open_shift_modal", nil)
}

// getCashForm opens the paid-in / paid-out / safe-drop dialog.
func (s *Server) getCashForm(w http.ResponseWriter, r *http.Request) {
	shift, err := s.store.Shift(r.Context(), pathID(r, "id"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	kind := queryString(r, "kind")
	labels := map[string]string{"in": "Cash in", "out": "Cash out", "drop": "Safe drop"}
	label, ok := labels[kind]
	if !ok {
		kind, label = "in", labels["in"]
	}
	s.renderFragment(w, r, "shifts", "cash_modal", map[string]any{
		"Shift":     shift,
		"Kind":      kind,
		"KindLabel": label,
	})
}

// getCloseShiftForm shows the expected cash and asks for the counted total.
func (s *Server) getCloseShiftForm(w http.ResponseWriter, r *http.Request) {
	shift, err := s.store.Shift(r.Context(), pathID(r, "id"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.renderFragment(w, r, "shifts", "close_shift_modal", map[string]any{"Shift": shift})
}

func (s *Server) postOpenShift(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		s.fail(w, r, err)
		return
	}
	user := currentUser(r)
	shift, err := s.store.OpenShift(r.Context(), user.ID, formMoney(r, "opening_float"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.store.Audit(r.Context(), user.ID, "shift opened", "shift", shift.ID,
		"float "+shift.OpeningFloat.String())
	s.toast(w, "success", s.tr(r).T("toast.shift_open", shift.OpeningFloat.String()))
	s.closeModal(w)
	w.Header().Set("HX-Redirect", "/shifts")
	w.WriteHeader(http.StatusOK)
}

func (s *Server) getShift(w http.ResponseWriter, r *http.Request) {
	shift, err := s.store.Shift(r.Context(), pathID(r, "id"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	movements, err := s.store.CashMovements(r.Context(), shift.ID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	sales, err := s.store.Sales(r.Context(), store.SaleFilter{ShiftID: shift.ID, Limit: 200})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.renderPage(w, r, "shift_detail", map[string]any{
		"Title":     s.tr(r).T("title.shift", shift.UserName),
		"Nav":       "shifts",
		"Shift":     shift,
		"Movements": movements,
		"Sales":     sales,
	})
}

func (s *Server) postCloseShift(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		s.fail(w, r, err)
		return
	}
	shiftID := pathID(r, "id")
	shift, err := s.store.CloseShift(r.Context(), shiftID, formMoney(r, "counted_cash"), formString(r, "notes"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.store.Audit(r.Context(), currentUser(r).ID, "shift closed", "shift", shiftID,
		"over/short "+shift.OverShort.String())

	switch {
	case shift.OverShort == 0:
		s.toast(w, "success", s.tr(r).T("toast.shift_closed_balanced"))
	case shift.OverShort > 0:
		s.toast(w, "info", s.tr(r).T("toast.shift_closed_over", shift.OverShort.String()))
	default:
		s.toast(w, "info", s.tr(r).T("toast.shift_closed_short", shift.OverShort.Abs().String()))
	}
	s.closeModal(w)
	w.Header().Set("HX-Redirect", "/shifts/"+r.PathValue("id"))
	w.WriteHeader(http.StatusOK)
}

func (s *Server) postCashMovement(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		s.fail(w, r, err)
		return
	}
	shiftID := pathID(r, "id")
	kind := formString(r, "kind")
	amount := formMoney(r, "amount")

	if err := s.store.RecordCash(r.Context(), shiftID, currentUser(r).ID, kind, amount, formString(r, "reason")); err != nil {
		s.fail(w, r, err)
		return
	}
	label := map[string]string{"in": "Cash in", "out": "Cash out", "drop": "Safe drop"}[kind]
	s.toast(w, "success", s.tr(r).T("toast.cash_movement_recorded", label, amount.String()))
	s.closeModal(w)

	shift, err := s.store.Shift(r.Context(), shiftID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	movements, err := s.store.CashMovements(r.Context(), shiftID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.renderFragment(w, r, "shifts", "shift_state", map[string]any{
		"Current":   &shift,
		"Movements": movements,
	})
}
