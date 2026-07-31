package i18n

import (
	"strings"
	"time"
)

// FormatTime formats a time and then swaps the English names Go's formatter
// hardcodes for the ones in the catalogue.
//
// Substituting after the fact — rather than assembling the string from parts —
// keeps every caller's layout string working unchanged, and the replacements
// are unambiguous because a localised month name never contains a Latin month
// abbreviation or AM/PM.
func (c *Catalogue) FormatTime(t time.Time, layout string) string {
	t = t.Local()
	out := t.Format(layout)
	if c.locale == EN {
		return out
	}
	// Longest first: "January" contains "Jan".
	if long := t.Format("January"); strings.Contains(out, long) {
		out = strings.Replace(out, long, c.T("month.long."+strings.ToLower(t.Format("Jan"))), 1)
	} else if short := t.Format("Jan"); strings.Contains(out, short) {
		out = strings.Replace(out, short, c.T("month.short."+strings.ToLower(short)), 1)
	}
	for _, half := range []string{"AM", "PM"} {
		if strings.Contains(out, half) {
			out = strings.Replace(out, half, c.T("time."+strings.ToLower(half)), 1)
			break
		}
	}
	return out
}
