package i18n

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// A missing message silently falls through to English, which is the right
// behaviour on the counter but would happily hide a half-finished translation.
// This is the check that stops it hiding.
func TestEveryLocaleCoversEnglish(t *testing.T) {
	base := For(EN)
	for _, loc := range Locales() {
		if loc == EN {
			continue
		}
		c := For(loc)
		var missing []string
		for _, key := range base.Keys() {
			if !c.Has(key) {
				missing = append(missing, key)
			}
		}
		if len(missing) > 0 {
			sort.Strings(missing)
			t.Errorf("locale %s is missing %d message(s):\n  %s",
				loc, len(missing), strings.Join(missing, "\n  "))
		}
	}
}

// A key defined only in a translation is dead weight: nothing looks it up,
// because English is where the call sites come from.
func TestNoOrphanKeys(t *testing.T) {
	base := For(EN)
	for _, loc := range Locales() {
		if loc == EN {
			continue
		}
		for _, key := range For(loc).Keys() {
			if !base.Has(key) {
				t.Errorf("locale %s defines %q, which English does not", loc, key)
			}
		}
	}
}

// If English says "%d items" and the translation forgets the verb, Sprintf
// renders "%!(EXTRA int=3)" on a real page. Verb sets have to match.
func TestFormatVerbsMatch(t *testing.T) {
	verb := regexp.MustCompile(`%(?:\[\d+\])?[-+ #0]*[\d.]*[a-zA-Z%]`)
	countVerbs := func(s string) []string {
		var out []string
		for _, v := range verb.FindAllString(s, -1) {
			if v == "%%" {
				continue
			}
			out = append(out, v)
		}
		sort.Strings(out)
		return out
	}

	base := For(EN)
	for _, loc := range Locales() {
		if loc == EN {
			continue
		}
		c := For(loc)
		for _, key := range base.Keys() {
			if !c.Has(key) {
				continue // already reported by the parity test
			}
			want := countVerbs(base.messages[key])
			got := countVerbs(c.messages[key])
			if strings.Join(want, ",") != strings.Join(got, ",") {
				t.Errorf("%s: key %q has verbs %v in English but %v in %s",
					loc, key, want, got, loc)
			}
		}
	}
}

// Every message should survive being formatted with the arguments its verbs
// ask for, without Sprintf complaining — no %!s(int=…), no (MISSING), no EXTRA.
func TestMessagesFormatCleanly(t *testing.T) {
	verb := regexp.MustCompile(`%(?:\[\d+\])?[-+ #0]*[\d.]*([a-zA-Z%])`)
	for _, loc := range Locales() {
		c := For(loc)
		for _, key := range c.Keys() {
			msg := c.messages[key]
			var args []any
			for _, m := range verb.FindAllStringSubmatch(msg, -1) {
				switch m[1] {
				case "%":
					continue
				case "d":
					args = append(args, 3)
				case "g", "f", "e":
					args = append(args, 2.5)
				default: // s, v, q and friends
					args = append(args, "x")
				}
			}
			if len(args) == 0 {
				continue
			}
			out := fmt.Sprintf(msg, args...)
			if strings.Contains(out, "%!") {
				t.Errorf("%s: key %q does not format cleanly: %s", loc, key, out)
			}
		}
	}
}

func TestParse(t *testing.T) {
	cases := []struct {
		in   string
		want Locale
		ok   bool
	}{
		{"en", EN, true},
		{"my", MY, true},
		{"MY", MY, true},
		{"my-MM", MY, true},
		{"my_MM", MY, true},
		{"bur", MY, true}, // the older ISO 639-2 code
		{"", EN, false},
		{"fr", EN, false},
		{"  en  ", EN, true},
	}
	for _, c := range cases {
		got, ok := Parse(c.in)
		if got != c.want || ok != c.ok {
			t.Errorf("Parse(%q) = %q,%v; want %q,%v", c.in, got, ok, c.want, c.ok)
		}
	}
}

func TestFromAcceptLanguage(t *testing.T) {
	cases := []struct {
		in   string
		want Locale
		ok   bool
	}{
		{"my", MY, true},
		{"my-MM,my;q=0.9,en;q=0.8", MY, true},
		{"en-GB,en;q=0.9", EN, true},
		// A language we don't ship must not shadow one we do.
		{"fr-FR,fr;q=0.9,my;q=0.5", MY, true},
		// Higher q wins regardless of order.
		{"en;q=0.3,my;q=0.9", MY, true},
		{"my;q=0.9,en;q=0.95", EN, true},
		{"fr,de", EN, false},
		{"", EN, false},
		// q=0 means "not acceptable", so it must not be selected.
		{"my;q=0", EN, false},
		{"garbage;;;q=x", EN, false},
	}
	for _, c := range cases {
		got, ok := FromAcceptLanguage(c.in)
		if got != c.want || ok != c.ok {
			t.Errorf("FromAcceptLanguage(%q) = %q,%v; want %q,%v", c.in, got, ok, c.want, c.ok)
		}
	}
}

func TestResolveOrder(t *testing.T) {
	// The cookie is the person at the till making a choice; it beats both the
	// store default and the browser.
	r := httptest.NewRequest("GET", "/", nil)
	r.AddCookie(&http.Cookie{Name: CookieName, Value: "my"})
	r.Header.Set("Accept-Language", "en")
	if got := Resolve(r, "en"); got != MY {
		t.Errorf("cookie should win: got %q", got)
	}

	// No cookie: the store default beats the browser.
	r = httptest.NewRequest("GET", "/", nil)
	r.Header.Set("Accept-Language", "en")
	if got := Resolve(r, "my"); got != MY {
		t.Errorf("store default should beat Accept-Language: got %q", got)
	}

	// Neither: fall back to what the browser asks for.
	r = httptest.NewRequest("GET", "/", nil)
	r.Header.Set("Accept-Language", "my-MM,my;q=0.9")
	if got := Resolve(r, ""); got != MY {
		t.Errorf("Accept-Language should apply: got %q", got)
	}

	// A junk cookie must not take the till down, nor override a good default.
	r = httptest.NewRequest("GET", "/", nil)
	r.AddCookie(&http.Cookie{Name: CookieName, Value: "not-a-language"})
	if got := Resolve(r, "my"); got != MY {
		t.Errorf("bad cookie should fall through to the store default: got %q", got)
	}

	// Nothing anywhere.
	r = httptest.NewRequest("GET", "/", nil)
	if got := Resolve(r, ""); got != Default {
		t.Errorf("empty request should give the default: got %q", got)
	}
}

func TestUnknownKeyReturnsTheKey(t *testing.T) {
	// Returning the key makes a gap visible on the page rather than rendering
	// as an empty space nobody spots.
	if got := For(EN).T("no.such.key"); got != "no.such.key" {
		t.Errorf("unknown key returned %q", got)
	}
	if got := For(MY).T("no.such.key"); got != "no.such.key" {
		t.Errorf("unknown key returned %q in my", got)
	}
}

func TestUnknownLocaleFallsBackToDefault(t *testing.T) {
	c := For(Locale("fr"))
	if c.Locale() != Default {
		t.Errorf("For(fr) gave locale %q, want %q", c.Locale(), Default)
	}
}
