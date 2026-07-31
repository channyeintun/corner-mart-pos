package server

import (
	"encoding/csv"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/channyeintun/pos/internal/store"
)

// reportData builds whichever report the query string asks for. Keeping them
// in one place means the period picker and the CSV export work for all of them.
func (s *Server) reportData(r *http.Request) (map[string]any, error) {
	from, to, label, period := dateRange(r, s.tr(r))
	report := queryString(r, "report")
	if report == "" {
		report = "overview"
	}

	totals, err := s.store.PeriodTotals(r.Context(), from, to)
	if err != nil {
		return nil, err
	}

	data := map[string]any{
		"Report":     report,
		"RangeLabel": label,
		"Period":     period,
		"From":       from,
		"To":         to.AddDate(0, 0, -1),
		"Totals":     totals,
	}

	switch report {
	case "overview":
		bucket := "day"
		if to.Sub(from) <= 48*time.Hour {
			bucket = "hour"
		}
		series, err := s.store.SalesSeries(r.Context(), from, to, bucket)
		if err != nil {
			return nil, err
		}
		categories, err := s.store.SalesByCategory(r.Context(), from, to)
		if err != nil {
			return nil, err
		}
		products, err := s.store.SalesByProduct(r.Context(), from, to, 10)
		if err != nil {
			return nil, err
		}
		methods, err := s.store.SalesByPaymentMethod(r.Context(), from, to)
		if err != nil {
			return nil, err
		}
		data["Series"] = series
		data["MaxSeries"] = maxSeries(series)
		data["Categories"] = categories
		data["Products"] = products
		data["Methods"] = methods

	case "products":
		rows, err := s.store.SalesByProduct(r.Context(), from, to, 100)
		if err != nil {
			return nil, err
		}
		data["Rows"] = rows
		data["RowTitle"] = "Product"

	case "categories":
		rows, err := s.store.SalesByCategory(r.Context(), from, to)
		if err != nil {
			return nil, err
		}
		data["Rows"] = rows
		data["RowTitle"] = "Category"

	case "cashiers":
		rows, err := s.store.SalesByCashier(r.Context(), from, to)
		if err != nil {
			return nil, err
		}
		data["Rows"] = rows
		data["RowTitle"] = "Cashier"

	case "payments":
		rows, err := s.store.SalesByPaymentMethod(r.Context(), from, to)
		if err != nil {
			return nil, err
		}
		data["Rows"] = rows
		data["RowTitle"] = "Payment method"

	case "tax":
		rows, err := s.store.TaxReport(r.Context(), from, to)
		if err != nil {
			return nil, err
		}
		data["TaxRows"] = rows

	case "inventory":
		valuation, err := s.store.InventoryValuation(r.Context())
		if err != nil {
			return nil, err
		}
		low, err := s.store.Products(r.Context(), store.ProductFilter{Stock: "low", Sort: "stock", Limit: 100})
		if err != nil {
			return nil, err
		}
		dead, err := s.store.DeadStock(r.Context(), time.Now().AddDate(0, 0, -30), 50)
		if err != nil {
			return nil, err
		}
		data["Valuation"] = valuation
		data["LowStock"] = low
		data["DeadStock"] = dead

	case "waste":
		rows, err := s.store.WasteReport(r.Context(), from, to)
		if err != nil {
			return nil, err
		}
		var total int64
		var units float64
		for _, w := range rows {
			total += int64(w.Value)
			units += w.Qty
		}
		data["WasteRows"] = rows
		data["WasteTotal"] = total
		data["WasteUnits"] = units

	case "shifts":
		shifts, err := s.store.Shifts(r.Context(), 60)
		if err != nil {
			return nil, err
		}
		data["Shifts"] = shifts

	default:
		return nil, fmt.Errorf("report: %w: unknown report %q", store.ErrNotFound, report)
	}
	return data, nil
}

func (s *Server) getReports(w http.ResponseWriter, r *http.Request) {
	data, err := s.reportData(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	data["Title"] = s.tr(r).T("common.reports")
	data["Nav"] = "reports"
	s.renderPage(w, r, "reports", data)
}

// getReportData swaps just the report body when the period or report changes.
func (s *Server) getReportData(w http.ResponseWriter, r *http.Request) {
	data, err := s.reportData(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.renderFragment(w, r, "reports", "report_body", data)
}

// getReportExport streams the current report as CSV for a spreadsheet.
func (s *Server) getReportExport(w http.ResponseWriter, r *http.Request) {
	from, to, label, _ := dateRange(r, s.tr(r))
	report := queryString(r, "report")
	if report == "" {
		report = "products"
	}

	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition",
		fmt.Sprintf(`attachment; filename="%s-%s.csv"`, report, from.Format("2006-01-02")))

	cw := csv.NewWriter(w)
	defer cw.Flush()
	cw.Write([]string{"Report", report, "Period", label})
	cw.Write(nil)

	switch report {
	case "tax":
		rows, err := s.store.TaxReport(r.Context(), from, to)
		if err != nil {
			s.log.Error("export tax", "error", err)
			return
		}
		cw.Write([]string{"Rate %", "Net", "Tax", "Gross", "Sales"})
		for _, t := range rows {
			cw.Write([]string{t.Percent(), t.Net.String(), t.Tax.String(), t.Gross.String(), strconv.Itoa(t.Count)})
		}

	case "inventory":
		products, err := s.store.Products(r.Context(), store.ProductFilter{Sort: "name"})
		if err != nil {
			s.log.Error("export inventory", "error", err)
			return
		}
		cw.Write([]string{"SKU", "Name", "Category", "On hand", "Unit", "Cost", "Price", "Stock value"})
		for _, p := range products {
			cw.Write([]string{
				p.SKU, p.Name, p.CategoryName,
				strconv.FormatFloat(p.StockQty, 'f', -1, 64), p.Unit,
				p.Cost.String(), p.Price.String(), p.StockValue().String(),
			})
		}

	case "waste":
		rows, err := s.store.WasteReport(r.Context(), from, to)
		if err != nil {
			s.log.Error("export waste", "error", err)
			return
		}
		cw.Write([]string{"Product", "Units", "Cost value"})
		for _, x := range rows {
			cw.Write([]string{x.Name, strconv.FormatFloat(x.Qty, 'f', -1, 64), x.Value.String()})
		}

	case "shifts":
		shifts, err := s.store.Shifts(r.Context(), 200)
		if err != nil {
			s.log.Error("export shifts", "error", err)
			return
		}
		cw.Write([]string{"Cashier", "Opened", "Closed", "Sales", "Float", "Expected cash", "Counted", "Over/short"})
		for _, sh := range shifts {
			closed := ""
			if sh.ClosedAt != nil {
				closed = sh.ClosedAt.Local().Format(time.RFC3339)
			}
			cw.Write([]string{
				sh.UserName, sh.OpenedAt.Local().Format(time.RFC3339), closed,
				sh.SalesTotal.String(), sh.OpeningFloat.String(),
				sh.ExpectedCash.String(), sh.CountedCash.String(), sh.OverShort.String(),
			})
		}

	default:
		var (
			rows []store.GroupRow
			err  error
		)
		switch report {
		case "categories":
			rows, err = s.store.SalesByCategory(r.Context(), from, to)
		case "cashiers":
			rows, err = s.store.SalesByCashier(r.Context(), from, to)
		case "payments":
			rows, err = s.store.SalesByPaymentMethod(r.Context(), from, to)
		default:
			rows, err = s.store.SalesByProduct(r.Context(), from, to, 1000)
		}
		if err != nil {
			s.log.Error("export report", "report", report, "error", err)
			return
		}
		cw.Write([]string{"Name", "Units", "Revenue", "Cost", "Profit", "Sales", "Share %"})
		for _, g := range rows {
			cw.Write([]string{
				g.Label,
				strconv.FormatFloat(g.Qty, 'f', -1, 64),
				g.Revenue.String(), g.Cost.String(), g.Profit.String(),
				strconv.Itoa(g.Count),
				strconv.FormatFloat(g.Share, 'f', 1, 64),
			})
		}
	}
}
