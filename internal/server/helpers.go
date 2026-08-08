package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/channyeintun/pos/internal/i18n"
	"github.com/channyeintun/pos/internal/models"
	"github.com/channyeintun/pos/internal/money"
	"github.com/channyeintun/pos/internal/store"
)

// isHTMX reports whether htmx issued this request.
func isHTMX(r *http.Request) bool { return r.Header.Get("HX-Request") == "true" }

// localeFor resolves the language for a request.
func localeFor(r *http.Request, settings store.Settings) i18n.Locale {
	return i18n.Resolve(r, settings.Language)
}

// tr returns the message catalogue for a request, for handler-side text —
// flashes, toasts, and error messages that never pass through a template.
func (s *Server) tr(r *http.Request) *i18n.Catalogue {
	settings, err := s.store.Settings(r.Context())
	if err != nil {
		s.log.Error("load settings for locale", "error", err)
	}
	return i18n.For(localeFor(r, settings))
}

// view assembles the data every template expects, merged with page data.
//
// Handlers pass a flat map so templates read `.Products` rather than
// `.Data.Products`; the shared keys are filled in here.
func (s *Server) view(r *http.Request, data map[string]any) map[string]any {
	if data == nil {
		data = map[string]any{}
	}
	user := currentUser(r)
	settings, err := s.store.Settings(r.Context())
	if err != nil {
		s.log.Error("load settings", "error", err)
	}
	data["User"] = user
	data["Settings"] = settings
	// The renderer reads Locale off this map to pick a template set, so setting
	// it here — the one place every page and fragment passes through — is what
	// keeps a response from rendering half in one language and half in another.
	data["Locale"] = localeFor(r, settings)
	data["Languages"] = i18n.Languages()
	data["CSRF"] = csrfToken(r)
	data["Now"] = time.Now()
	data["Path"] = r.URL.Path
	// Named URLQuery, not Query: pages carry their own "Query" search term and
	// the shell must not clobber it.
	data["URLQuery"] = r.URL.Query()
	data["BaseQuery"] = baseQuery(r)
	data["AssetV"] = s.assetVer
	data["HasAssistant"] = s.assistantReady(r)
	if _, ok := data["Nav"]; !ok {
		data["Nav"] = navKey(r.URL.Path)
	}
	if _, ok := data["Title"]; !ok {
		data["Title"] = settings.StoreName
	}

	// The register badge and low-stock count ride along on every page so the
	// shell always reflects reality without a second round trip.
	if user.ID != 0 {
		if shift, err := s.store.OpenShiftFor(r.Context(), user.ID); err == nil {
			data["OpenShift"] = &shift
		}
		if held, err := s.store.HeldSales(r.Context()); err == nil {
			data["HeldCount"] = len(held)
		}
		if n, err := s.store.CountProducts(r.Context(), store.ProductFilter{Stock: "low"}); err == nil {
			data["LowStockCount"] = n
		}
	}
	return data
}

// navKey maps a path to the sidebar item that should look active.
func navKey(path string) string {
	switch {
	case path == "/" || strings.HasPrefix(path, "/dashboard"):
		return "dashboard"
	case strings.HasPrefix(path, "/register"):
		return "register"
	case strings.HasPrefix(path, "/sales"):
		return "sales"
	case strings.HasPrefix(path, "/products"), strings.HasPrefix(path, "/categories"), strings.HasPrefix(path, "/suppliers"):
		return "products"
	case strings.HasPrefix(path, "/promotions"):
		return "promotions"
	case strings.HasPrefix(path, "/inventory"):
		return "inventory"
	case strings.HasPrefix(path, "/purchasing"):
		return "purchasing"
	case strings.HasPrefix(path, "/reports"):
		return "reports"
	case strings.HasPrefix(path, "/accounting"), strings.HasPrefix(path, "/expenses"),
		strings.HasPrefix(path, "/payables"):
		return "accounting"
	case strings.HasPrefix(path, "/customers"):
		return "customers"
	case strings.HasPrefix(path, "/shifts"):
		return "shifts"
	case strings.HasPrefix(path, "/settings"), strings.HasPrefix(path, "/staff"):
		return "settings"
	}
	return ""
}

// renderPage writes a page. htmx navigations receive only the swapped region
// (which carries its own <title>, so the tab updates); everything else gets a
// complete document, keeping the app usable without JavaScript.
func (s *Server) renderPage(w http.ResponseWriter, r *http.Request, page string, data map[string]any) {
	full := s.view(r, data)
	var err error
	switch {
	case r.Header.Get("HX-History-Restore-Request") == "true":
		// Back or forward: htmx refills the history element, so send exactly
		// what belongs inside it.
		err = s.render.Fragment(w, http.StatusOK, page, "restore", full)
	case isHTMX(r):
		// "fragment" carries the <title> and the out-of-band shell updates
		// alongside the swapped region.
		err = s.render.Fragment(w, http.StatusOK, page, "fragment", full)
	default:
		err = s.render.Page(w, http.StatusOK, page, full)
	}
	if err != nil {
		s.log.Error("render page", "page", page, "error", err)
		http.Error(w, "Template error: "+err.Error(), http.StatusInternalServerError)
	}
}

// renderFragment writes one named template from a page's set.
func (s *Server) renderFragment(w http.ResponseWriter, r *http.Request, page, name string, data map[string]any) {
	if err := s.render.Fragment(w, http.StatusOK, page, name, s.view(r, data)); err != nil {
		s.log.Error("render fragment", "page", page, "fragment", name, "error", err)
		http.Error(w, "Template error: "+err.Error(), http.StatusInternalServerError)
	}
}

// toast queues a notification for the client. The htmx trigger header fires an
// event the shell listens for, so any response can raise one.
func (s *Server) toast(w http.ResponseWriter, kind, message string) {
	payload, err := json.Marshal(map[string]any{
		"pos:toast": map[string]string{"kind": kind, "message": message},
	})
	if err != nil {
		return
	}
	existing := w.Header().Get("HX-Trigger")
	if existing == "" {
		w.Header().Set("HX-Trigger", string(payload))
		return
	}
	// Merge with an already-queued trigger so neither is lost.
	var merged map[string]any
	if json.Unmarshal([]byte(existing), &merged) == nil {
		merged["pos:toast"] = map[string]string{"kind": kind, "message": message}
		if b, err := json.Marshal(merged); err == nil {
			w.Header().Set("HX-Trigger", string(b))
		}
	}
}

// trigger queues an arbitrary client-side event.
func (s *Server) trigger(w http.ResponseWriter, name string, detail any) {
	existing := w.Header().Get("HX-Trigger")
	merged := map[string]any{}
	if existing != "" {
		json.Unmarshal([]byte(existing), &merged)
	}
	merged[name] = detail
	if b, err := json.Marshal(merged); err == nil {
		w.Header().Set("HX-Trigger", string(b))
	}
}

// fail reports a recoverable problem: the user sees a toast and nothing on the
// page is replaced. Genuine server faults are logged and reported generically.
func (s *Server) fail(w http.ResponseWriter, r *http.Request, err error) {
	message := userMessage(err)
	switch {
	case errors.Is(err, store.ErrNotFound):
		s.log.Info("not found", "path", r.URL.Path, "error", err)
	case errors.Is(err, store.ErrConflict), errors.Is(err, store.ErrForbidden):
		s.log.Info("rejected", "path", r.URL.Path, "error", err)
	default:
		s.log.Error("request failed", "path", r.URL.Path, "error", err)
		message = "Something went wrong. Please try again."
	}

	if isHTMX(r) {
		s.toast(w, "error", message)
		w.Header().Set("HX-Reswap", "none")
		w.WriteHeader(http.StatusOK)
		return
	}
	status := http.StatusBadRequest
	if errors.Is(err, store.ErrNotFound) {
		status = http.StatusNotFound
	}
	w.WriteHeader(status)
	s.renderPage(w, r, "error", map[string]any{
		"Title": s.tr(r).T("error.something_went_wrong"), "Code": status, "Message": message,
	})
}

// userMessage strips the internal operation prefix from a wrapped store error,
// leaving the part written for a human.
func userMessage(err error) string {
	msg := err.Error()
	for _, sentinel := range []string{"conflict: ", "not found", "forbidden"} {
		if i := strings.Index(msg, sentinel); i >= 0 {
			tail := strings.TrimSpace(msg[i+len(sentinel):])
			if tail != "" {
				return capitalise(tail)
			}
			switch sentinel {
			case "not found":
				return "That record no longer exists."
			case "forbidden":
				return "That is not allowed."
			}
		}
	}
	if i := strings.LastIndex(msg, ": "); i > 0 {
		return capitalise(msg[i+2:])
	}
	return capitalise(msg)
}

func capitalise(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

// notFound renders the 404 page.
func (s *Server) notFound(w http.ResponseWriter, r *http.Request) {
	s.fail(w, r, fmt.Errorf("page: %w", store.ErrNotFound))
}

// --- request parsing --------------------------------------------------------

// pathID reads a numeric path segment.
func pathID(r *http.Request, name string) int64 {
	id, _ := strconv.ParseInt(r.PathValue(name), 10, 64)
	return id
}

// formInt reads an integer form field.
func formInt(r *http.Request, name string) int64 {
	v, _ := strconv.ParseInt(strings.TrimSpace(r.PostFormValue(name)), 10, 64)
	return v
}

// formFloat reads a decimal form field.
func formFloat(r *http.Request, name string) float64 {
	v, _ := strconv.ParseFloat(strings.TrimSpace(r.PostFormValue(name)), 64)
	return v
}

// formMoney reads a money field, tolerating symbols and separators.
func formMoney(r *http.Request, name string) money.Amount {
	a, _ := money.Parse(r.PostFormValue(name))
	return a
}

// formBool reads a checkbox.
func formBool(r *http.Request, name string) bool {
	switch strings.ToLower(strings.TrimSpace(r.PostFormValue(name))) {
	case "1", "true", "on", "yes":
		return true
	}
	return false
}

// formString reads and trims a text field.
func formString(r *http.Request, name string) string {
	return strings.TrimSpace(r.PostFormValue(name))
}

// baseQuery re-encodes the request's query string without the page number, so
// paging links can append their own without piling up duplicates.
func baseQuery(r *http.Request) string {
	values := r.URL.Query()
	values.Del("page")
	return values.Encode()
}

// parseInt reads an integer from an arbitrary string.
func parseInt(v string) (int64, error) {
	return strconv.ParseInt(strings.TrimSpace(v), 10, 64)
}

// formIndex reads the i-th value of a repeated form field, which is how the
// line-item tables post parallel arrays of ids, quantities, and costs.
func formIndex(r *http.Request, name string, i int) string {
	values := r.PostForm[name]
	if i < 0 || i >= len(values) {
		return ""
	}
	return strings.TrimSpace(values[i])
}

// formIndexFloat reads the i-th value of a repeated form field as a number.
func formIndexFloat(r *http.Request, name string, i int) float64 {
	v, _ := strconv.ParseFloat(formIndex(r, name, i), 64)
	return v
}

// queryInt reads an integer query parameter.
func queryInt(r *http.Request, name string) int64 {
	v, _ := strconv.ParseInt(strings.TrimSpace(r.URL.Query().Get(name)), 10, 64)
	return v
}

// queryString reads and trims a query parameter.
func queryString(r *http.Request, name string) string {
	return strings.TrimSpace(r.URL.Query().Get(name))
}

// queryDate reads a yyyy-mm-dd query parameter in local time.
func queryDate(r *http.Request, name string) (time.Time, bool) {
	v := queryString(r, name)
	if v == "" {
		return time.Time{}, false
	}
	t, err := time.ParseInLocation("2006-01-02", v, time.Local)
	if err != nil {
		return time.Time{}, false
	}
	return t, true
}

// dateRange resolves the from/to/period query parameters used by the reports
// and history screens into a concrete window.
func dateRange(r *http.Request, cat *i18n.Catalogue) (from, to time.Time, label, period string) {
	now := time.Now()
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	period = queryString(r, "period")

	if f, ok := queryDate(r, "from"); ok {
		t, ok2 := queryDate(r, "to")
		if !ok2 {
			t = today
		}
		return f, t.AddDate(0, 0, 1), cat.FormatTime(f, "2 Jan") + " – " + cat.FormatTime(t, "2 Jan 2006"), "custom"
	}

	switch period {
	case "yesterday":
		return today.AddDate(0, 0, -1), today, cat.T("common.yesterday"), period
	case "7d":
		return today.AddDate(0, 0, -6), today.AddDate(0, 0, 1), cat.T("sales.last_7_days"), period
	case "30d":
		return today.AddDate(0, 0, -29), today.AddDate(0, 0, 1), cat.T("sales.last_30_days"), period
	case "month":
		start := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, now.Location())
		return start, start.AddDate(0, 1, 0), cat.FormatTime(start, "January 2006"), period
	case "all":
		return time.Date(2000, 1, 1, 0, 0, 0, 0, now.Location()), today.AddDate(0, 0, 1), cat.T("common.all_time"), period
	default:
		return today, today.AddDate(0, 0, 1), cat.T("common.today"), "today"
	}
}

// slogLevelFor maps an HTTP status to a log level.
func slogLevelFor(status int) slog.Level {
	switch {
	case status >= 500:
		return slog.LevelError
	case status >= 400:
		return slog.LevelWarn
	default:
		return slog.LevelInfo
	}
}

// requireShift resolves the shift a sale should be booked against, honouring
// the "require an open shift" setting.
func (s *Server) requireShift(r *http.Request, user models.User) (int64, error) {
	settings, err := s.store.Settings(r.Context())
	if err != nil {
		return 0, err
	}
	shift, err := s.store.OpenShiftFor(r.Context(), user.ID)
	if err == nil {
		return shift.ID, nil
	}
	if !settings.RequireShift {
		return 0, nil
	}
	return 0, fmt.Errorf("checkout: %w: open your shift before taking payments", store.ErrConflict)
}
