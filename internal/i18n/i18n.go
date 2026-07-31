// Package i18n holds the message catalogues and resolves which one a request
// should be answered in.
//
// The catalogues are flat key/value JSON files embedded in the binary, so a
// translation ships with the executable and needs no files on the counter
// machine. English is the source language: its catalogue defines the set of
// keys every other locale is expected to cover, and TestCatalogueParity holds
// them to it.
package i18n

import (
	"embed"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
)

//go:embed locales/*.json
var files embed.FS

// Locale is a BCP 47 language tag, narrowed to the ones we actually ship.
type Locale string

const (
	EN Locale = "en"
	MY Locale = "my"

	// Default is what an unrecognised or absent preference falls back to.
	Default = EN
)

// Language pairs a locale with the two names a switcher needs: the name in
// English, and the name as its own speakers write it.
type Language struct {
	Locale  Locale
	English string
	Native  string
}

var languages = []Language{
	{Locale: EN, English: "English", Native: "English"},
	{Locale: MY, English: "Burmese", Native: "မြန်မာ"},
}

// Catalogue is one locale's messages.
type Catalogue struct {
	locale   Locale
	messages map[string]string
	fallback *Catalogue
}

var catalogues = map[Locale]*Catalogue{}

func init() {
	entries, err := files.ReadDir("locales")
	if err != nil {
		panic("i18n: " + err.Error())
	}
	for _, e := range entries {
		name := strings.TrimSuffix(e.Name(), ".json")
		raw, err := files.ReadFile("locales/" + e.Name())
		if err != nil {
			panic("i18n: " + err.Error())
		}
		var msgs map[string]string
		if err := json.Unmarshal(raw, &msgs); err != nil {
			panic(fmt.Sprintf("i18n: %s: %v", e.Name(), err))
		}
		catalogues[Locale(name)] = &Catalogue{locale: Locale(name), messages: msgs}
	}
	base, ok := catalogues[EN]
	if !ok {
		panic("i18n: no English catalogue, nothing to fall back to")
	}
	// Every other locale falls through to English for a key it hasn't got, so a
	// half-finished translation degrades to a readable page rather than a page
	// full of dotted keys. The parity test is what stops that hiding a gap.
	for loc, c := range catalogues {
		if loc != EN {
			c.fallback = base
		}
	}
}

// For returns the catalogue for a locale, or the default one if it is unknown.
func For(loc Locale) *Catalogue {
	if c, ok := catalogues[loc]; ok {
		return c
	}
	return catalogues[Default]
}

// Locales lists the shipped locales in a stable order.
func Locales() []Locale {
	out := make([]Locale, 0, len(catalogues))
	for loc := range catalogues {
		out = append(out, loc)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

// Languages lists what a language switcher should offer.
func Languages() []Language { return languages }

// Locale reports which locale this catalogue speaks.
func (c *Catalogue) Locale() Locale { return c.locale }

// T looks up a message. Extra arguments are applied with fmt.Sprintf, so a
// message that interpolates uses ordinary Go verbs — and should use explicit
// argument indexes (%[1]s) wherever a translation might need a different word
// order than English.
func (c *Catalogue) T(key string, args ...any) string {
	msg, ok := c.messages[key]
	if !ok && c.fallback != nil {
		msg, ok = c.fallback.messages[key]
	}
	if !ok {
		// Returning the key makes a missing message obvious on the page instead
		// of rendering as a blank space nobody notices.
		return key
	}
	if len(args) == 0 {
		return msg
	}
	return fmt.Sprintf(msg, args...)
}

// Has reports whether the catalogue defines a key in its own right, ignoring
// the English fallback. The parity test uses it.
func (c *Catalogue) Has(key string) bool {
	_, ok := c.messages[key]
	return ok
}

// Keys returns every key the catalogue defines, sorted.
func (c *Catalogue) Keys() []string {
	out := make([]string, 0, len(c.messages))
	for k := range c.messages {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// Parse turns a string into a locale we ship, reporting whether it matched.
func Parse(s string) (Locale, bool) {
	s = strings.ToLower(strings.TrimSpace(s))
	if s == "" {
		return Default, false
	}
	// Accept a full tag like "my-MM" for the locale "my".
	if i := strings.IndexAny(s, "-_"); i > 0 {
		s = s[:i]
	}
	// Burmese has an older ISO 639-2 code still seen in the wild.
	if s == "bur" {
		s = "my"
	}
	if _, ok := catalogues[Locale(s)]; ok {
		return Locale(s), true
	}
	return Default, false
}

// FromAcceptLanguage picks the best shipped locale from an Accept-Language
// header. Quality values are honoured; anything unparseable is skipped rather
// than failing the whole header.
func FromAcceptLanguage(header string) (Locale, bool) {
	type candidate struct {
		loc Locale
		q   float64
	}
	var best candidate
	for _, part := range strings.Split(header, ",") {
		tag, params, _ := strings.Cut(strings.TrimSpace(part), ";")
		if tag == "" {
			continue
		}
		q := 1.0
		if _, qv, ok := strings.Cut(params, "q="); ok {
			if parsed, err := strconv.ParseFloat(strings.TrimSpace(qv), 64); err == nil {
				q = parsed
			}
		}
		loc, ok := Parse(tag)
		if !ok {
			continue
		}
		if q > best.q {
			best = candidate{loc: loc, q: q}
		}
	}
	if best.q == 0 {
		return Default, false
	}
	return best.loc, true
}

// CookieName is where a chosen language is remembered.
const CookieName = "pos_lang"

// Resolve decides the locale for a request: an explicit choice in the cookie
// wins, then the store's configured default, then what the browser asks for.
//
// The cookie comes first because the person at the till is the one who chose
// it, and their choice should survive a settings change made from the office.
func Resolve(r *http.Request, storeDefault string) Locale {
	if c, err := r.Cookie(CookieName); err == nil {
		if loc, ok := Parse(c.Value); ok {
			return loc
		}
	}
	if loc, ok := Parse(storeDefault); ok {
		return loc
	}
	if loc, ok := FromAcceptLanguage(r.Header.Get("Accept-Language")); ok {
		return loc
	}
	return Default
}
