package render

import (
	"encoding/json"
	"fmt"
	"html/template"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/channyeintun/pos/internal/i18n"
	"github.com/channyeintun/pos/internal/models"
	"github.com/channyeintun/pos/internal/money"
)

// funcs builds the function map for one locale. The catalogue is baked into
// the `t` closure rather than passed at call time, which is why the renderer
// compiles a separate template set per locale: templates can then write
// {{t "some.key"}} anywhere, including inside a range where `.` has moved and
// a data-carried translator would need $ to reach.
func funcs(cat *i18n.Catalogue) template.FuncMap {
	return template.FuncMap{
		"t":      cat.T,
		"locale": func() string { return string(cat.Locale()) },

		"money":     formatMoney,
		"moneyRaw":  func(a money.Amount) string { return a.Plain() },
		"cents":     func(a money.Amount) int64 { return int64(a) },
		"signed":    formatSignedMoney,
		"qty":       formatQty,
		"pct":       formatPct,
		"rate":      money.FormatRate,
		"date":      func(t time.Time) string { return localDate(cat, t, "2 Jan 2006") },
		"dateShort": func(t time.Time) string { return localDate(cat, t, "2 Jan") },
		"dateISO":   func(t time.Time) string { return t.Local().Format("2006-01-02") },
		"timeOnly":  func(t time.Time) string { return localDate(cat, t, "3:04 PM") },
		"datetime":  func(t time.Time) string { return localDate(cat, t, "2 Jan 2006, 3:04 PM") },
		"ago":       func(t time.Time) string { return humanAgo(cat, t) },
		"dur":       func(d time.Duration) string { return humanDuration(cat, d) },
		"ptrTime":   func(t *time.Time) time.Time { return derefTime(t) },
		"zeroTime":  func(t time.Time) bool { return t.IsZero() },

		"orderQty": orderQty,
		"mulMoney": func(a money.Amount, q float64) money.Amount { return a.Mul(q) },
		"subMoney": func(a, b money.Amount) money.Amount { return a - b },
		"addMoney": func(a, b money.Amount) money.Amount { return a + b },

		"add":   func(a, b int) int { return a + b },
		"sub":   func(a, b int) int { return a - b },
		"addf":  func(a, b float64) float64 { return a + b },
		"mulf":  func(a, b float64) float64 { return a * b },
		"seq":   seq,
		"until": func(n int) []int { return seq(0, n-1) },

		"dict":    dict,
		"list":    func(v ...any) []any { return v },
		"default": defaultVal,
		"ternary": func(cond bool, yes, no any) any {
			if cond {
				return yes
			}
			return no
		},
		"has":       contains,
		"json":      toJSON,
		"attr":      func(s string) template.HTMLAttr { return template.HTMLAttr(s) },
		"safe":      func(s string) template.HTML { return template.HTML(s) },
		"jsstr":     toJSString,
		"title":     titleCase,
		"upper":     strings.ToUpper,
		"lower":     strings.ToLower,
		"replace":   func(s, old, new string) string { return strings.ReplaceAll(s, old, new) },
		"trunc":     truncate,
		"initials":  initials,
		"firstName": firstName,
		"pluralize": func(n float64, one, many string) string {
			if math.Abs(n-1) < 1e-9 {
				return one
			}
			return many
		},
		"barWidth":    barWidth,
		"birthCutoff": birthCutoff,
	}
}

func formatMoney(v any) string {
	switch a := v.(type) {
	case money.Amount:
		return a.String()
	case int64:
		return money.Amount(a).String()
	case int:
		return money.Amount(a).String()
	default:
		return fmt.Sprint(v)
	}
}

func formatSignedMoney(v any) string {
	s := formatMoney(v)
	if strings.HasPrefix(s, "-") {
		return s
	}
	if s == "0.00" {
		return s
	}
	return "+" + s
}

// formatQty drops trailing zeros so "3" stays "3" but "0.35" keeps its decimals.
func formatQty(v any) string {
	var f float64
	switch n := v.(type) {
	case float64:
		f = n
	case float32:
		f = float64(n)
	case int:
		f = float64(n)
	case int64:
		f = float64(n)
	default:
		return fmt.Sprint(v)
	}
	if f == math.Trunc(f) && math.Abs(f) < 1e15 {
		return strconv.FormatInt(int64(f), 10)
	}
	return strings.TrimRight(strings.TrimRight(strconv.FormatFloat(f, 'f', 3, 64), "0"), ".")
}

func formatPct(v float64) string {
	return strconv.FormatFloat(v, 'f', 1, 64) + "%"
}

// localDate formats a time and then swaps the English names Go's formatter
// hardcodes for the ones in the catalogue. Substituting after the fact — rather
// than assembling the string from parts — keeps every caller's layout string
// working unchanged, and the replacements are unambiguous because a localised
// month name never contains a Latin month abbreviation or AM/PM.
func localDate(cat *i18n.Catalogue, t time.Time, layout string) string {
	t = t.Local()
	out := t.Format(layout)
	if cat.Locale() == i18n.EN {
		return out
	}
	if mon := t.Format("Jan"); strings.Contains(out, mon) {
		out = strings.Replace(out, mon, cat.T("month.short."+strings.ToLower(mon)), 1)
	}
	for _, half := range []string{"AM", "PM"} {
		if strings.Contains(out, half) {
			out = strings.Replace(out, half, cat.T("time."+strings.ToLower(half)), 1)
			break
		}
	}
	return out
}

func humanAgo(cat *i18n.Catalogue, t time.Time) string {
	d := time.Since(t)
	switch {
	case d < time.Minute:
		return cat.T("ago.just_now")
	case d < time.Hour:
		return cat.T("ago.minutes", int(d.Minutes()))
	case d < 24*time.Hour:
		return cat.T("ago.hours", int(d.Hours()))
	case d < 7*24*time.Hour:
		return cat.T("ago.days", int(d.Hours()/24))
	default:
		return localDate(cat, t, "2 Jan")
	}
}

func humanDuration(cat *i18n.Catalogue, d time.Duration) string {
	if d < time.Minute {
		return cat.T("duration.under_a_minute")
	}
	h := int(d.Hours())
	m := int(d.Minutes()) % 60
	if h == 0 {
		return cat.T("duration.minutes", m)
	}
	return cat.T("duration.hours_minutes", h, m)
}

func derefTime(t *time.Time) time.Time {
	if t == nil {
		return time.Time{}
	}
	return *t
}

func seq(from, to int) []int {
	if to < from {
		return nil
	}
	out := make([]int, 0, to-from+1)
	for i := from; i <= to; i++ {
		out = append(out, i)
	}
	return out
}

// dict builds a map for passing several values into a partial.
func dict(pairs ...any) (map[string]any, error) {
	if len(pairs)%2 != 0 {
		return nil, fmt.Errorf("dict: odd number of arguments (%d)", len(pairs))
	}
	m := make(map[string]any, len(pairs)/2)
	for i := 0; i < len(pairs); i += 2 {
		key, ok := pairs[i].(string)
		if !ok {
			return nil, fmt.Errorf("dict: key %d is %T, want string", i, pairs[i])
		}
		m[key] = pairs[i+1]
	}
	return m, nil
}

func defaultVal(fallback, v any) any {
	switch s := v.(type) {
	case nil:
		return fallback
	case string:
		if s == "" {
			return fallback
		}
	case int64:
		if s == 0 {
			return fallback
		}
	}
	return v
}

func contains(haystack []string, needle string) bool {
	for _, s := range haystack {
		if s == needle {
			return true
		}
	}
	return false
}

func toJSON(v any) (template.JS, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return "", fmt.Errorf("json: %w", err)
	}
	return template.JS(b), nil
}

// toJSString quotes a value for embedding in a JS string literal.
func toJSString(v any) template.JS {
	b, err := json.Marshal(fmt.Sprint(v))
	if err != nil {
		return template.JS(`""`)
	}
	return template.JS(b)
}

func titleCase(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

func truncate(n int, s string) string {
	runes := []rune(s)
	if len(runes) <= n {
		return s
	}
	if n <= 1 {
		return string(runes[:n])
	}
	return strings.TrimSpace(string(runes[:n-1])) + "…"
}

// orderQty suggests how much to buy: enough to clear the reorder level and
// land back at a sensible shelf quantity, rounded up to whole units.
func orderQty(p models.Product) float64 {
	target := p.ReorderQty
	if target <= 0 {
		target = p.ReorderLevel * 2
	}
	if target <= 0 {
		target = 1
	}
	need := target - p.StockQty
	if need < 1 {
		need = 1
	}
	return math.Ceil(need)
}

// birthCutoff returns the latest birth date that satisfies a minimum age, so
// the till can show the cashier a concrete date to check against.
func birthCutoff(minAge int) time.Time {
	return time.Now().AddDate(-minAge, 0, 0)
}

func firstName(name string) string {
	if f := strings.Fields(name); len(f) > 0 {
		return f[0]
	}
	return name
}

func initials(name string) string {
	fields := strings.Fields(name)
	switch len(fields) {
	case 0:
		return "?"
	case 1:
		if len(fields[0]) >= 2 {
			return strings.ToUpper(fields[0][:2])
		}
		return strings.ToUpper(fields[0])
	default:
		return strings.ToUpper(string(fields[0][0]) + string(fields[len(fields)-1][0]))
	}
}

// barWidth returns a CSS percentage for a value relative to a maximum.
func barWidth(value, max any) template.CSS {
	v, m := toFloat(value), toFloat(max)
	if m <= 0 {
		return template.CSS("0%")
	}
	pct := v / m * 100
	if pct < 0 {
		pct = 0
	}
	if pct > 100 {
		pct = 100
	}
	return template.CSS(strconv.FormatFloat(pct, 'f', 2, 64) + "%")
}

func toFloat(v any) float64 {
	switch n := v.(type) {
	case float64:
		return n
	case float32:
		return float64(n)
	case int:
		return float64(n)
	case int64:
		return float64(n)
	case money.Amount:
		return float64(n)
	}
	return 0
}
