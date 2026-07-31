package assistant

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

// The bug this file exists for: asked in Burmese, the model answered in
// Sinhala. Both are low-resource Brahmic scripts and a 2B model conflates them.
func TestDetectsSinhalaAnsweringForBurmese(t *testing.T) {
	my := LanguageFor("my")
	sinhala := "මෙම මාසයේ ආදායම $10,859.54 විය. ලාභය $6,377.92 විය."
	if !my.WrongScript(sinhala) {
		t.Error("a Sinhala answer was accepted as Burmese")
	}
	burmese := "ဤလအတွက် ဆိုင်၏ ဝင်ငွေမှာ $10,859.54 ဖြစ်ပြီး အမြတ်မှာ $6,377.92 ဖြစ်သည်။"
	if my.WrongScript(burmese) {
		t.Error("a genuine Burmese answer was rejected")
	}
}

// Amounts, SKUs and product names are Latin in every language this app ships,
// so Latin must never count against an answer.
func TestLatinDoesNotCountAsForeign(t *testing.T) {
	my := LanguageFor("my")
	mixed := "Cola 500ml (SKU-1008) ကုန်လက်ကျန် ၅ ခု ရှိပါသည်။ တန်ဖိုး $9.95 ဖြစ်သည်။"
	if my.WrongScript(mixed) {
		t.Error("Burmese with Latin product names and amounts was rejected")
	}
	// An entirely Latin answer has no foreign letters at all.
	if my.WrongScript("Revenue was $10,859.54 this month.") {
		t.Error("a Latin answer should not read as a foreign script")
	}
}

func TestEnglishRejectsAnotherScript(t *testing.T) {
	en := LanguageFor("en")
	if !en.WrongScript("මෙම මාසයේ ආදායම විය") {
		t.Error("Sinhala accepted as English")
	}
	if en.WrongScript("Revenue was $10,859.54 this month.") {
		t.Error("English rejected as English")
	}
}

// A borrowed word or a stray character is not a language change.
func TestAStrayForeignWordIsTolerated(t *testing.T) {
	my := LanguageFor("my")
	s := "ဤလအတွက် ဆိုင်၏ ဝင်ငွေမှာ $10,859.54 ဖြစ်ပါသည်။ ကုန်ပစ္စည်းများ အားလုံး ရောင်းချပြီး ဖြစ်ပါသည်။ ක"
	if my.WrongScript(s) {
		t.Error("one stray foreign letter should not condemn a Burmese answer")
	}
}

func TestUnknownLocaleFallsBackToEnglish(t *testing.T) {
	if LanguageFor("fr").Locale != "en" {
		t.Error("unknown locale should fall back to English")
	}
	if LanguageFor("").Locale != "en" {
		t.Error("empty locale should fall back to English")
	}
}

// The instruction has to name the language, or the model guesses at a cousin.
func TestInstructionNamesTheLanguageAndScript(t *testing.T) {
	got := LanguageFor("my").styleRules()
	for _, want := range []string{"Burmese", "မြန်မာဘာသာ", "Myanmar", "Sinhala", "Latin digits"} {
		if !strings.Contains(got, want) {
			t.Errorf("instruction is missing %q: %s", want, got)
		}
	}
}

func TestAgentSendsTheLanguageInstruction(t *testing.T) {
	eng := &fakeEngine{replies: []Reply{{Text: "ဤလအတွက် ဝင်ငွေမှာ $10.00 ဖြစ်သည်။"}}}
	a := &Agent{Engine: eng, Tools: NewToolset(), Language: LanguageFor("my")}
	if _, err := a.Run(context.Background(), nil, "q"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(eng.seen[0][0].Text, "Burmese") {
		t.Error("the system prompt did not name the language")
	}
}

// One retry, then give up and flag it — the shopkeeper is already waiting.
func TestWrongScriptIsRetriedOnce(t *testing.T) {
	eng := &fakeEngine{replies: []Reply{
		{Text: "මෙම මාසයේ ආදායම $10.00 විය."},       // Sinhala
		{Text: "ဤလအတွက် ဝင်ငွေမှာ $10.00 ဖြစ်သည်။"}, // corrected
	}}
	a := &Agent{Engine: eng, Tools: NewToolset(), Language: LanguageFor("my")}
	got, err := a.Run(context.Background(), nil, "q")
	if err != nil {
		t.Fatal(err)
	}
	if got.WrongLanguage {
		t.Error("a successful correction should not be flagged")
	}
	if !strings.Contains(got.Text, "ဝင်ငွေ") {
		t.Errorf("the corrected answer was not used: %q", got.Text)
	}
}

func TestPersistentWrongScriptIsFlaggedNotHidden(t *testing.T) {
	eng := &fakeEngine{replies: []Reply{
		{Text: "මෙම මාසයේ ආදායම $10,859.54 විය."},
		{Text: "මෙම මාසයේ ආදායම $10,859.54 විය."}, // still wrong
	}}
	a := &Agent{Engine: eng, Tools: NewToolset(), Language: LanguageFor("my")}
	got, err := a.Run(context.Background(), nil, "q")
	if err != nil {
		t.Fatal(err)
	}
	if !got.WrongLanguage {
		t.Error("a persistently wrong script should be flagged")
	}
	// The figures are still shown: they came from the database and are right
	// even when the words around them cannot be read.
	if !strings.Contains(got.Text, "10,859.54") {
		t.Errorf("the answer was thrown away: %q", got.Text)
	}
}

func TestEnglishNeedsNoRetry(t *testing.T) {
	eng := &fakeEngine{replies: []Reply{{Text: "Revenue was $10.00."}}}
	a := &Agent{Engine: eng, Tools: NewToolset(), Language: LanguageFor("en")}
	got, err := a.Run(context.Background(), nil, "q")
	if err != nil {
		t.Fatal(err)
	}
	if got.WrongLanguage || len(eng.seen) != 1 {
		t.Errorf("English answer triggered a retry: seen=%d flag=%v", len(eng.seen), got.WrongLanguage)
	}
}

var _ = json.Marshal

// The instruction to call a tool must come last.
//
// This is not a style preference. With the language and formatting rules
// appended after it, Gemma 4 E2B stopped calling tools for Burmese questions
// entirely and asked the shopkeeper what they meant instead. Ordering is load
// bearing, so it is asserted rather than left to whoever edits next.
func TestPromptKeepsToolCallingLast(t *testing.T) {
	for _, locale := range []string{"en", "my"} {
		p := SystemPromptFor(LanguageFor(locale))
		tool := strings.LastIndex(p, "Always call a tool")
		if tool < 0 {
			t.Fatalf("%s: the tool instruction is missing", locale)
		}
		for _, earlier := range []string{"Write in", "Never state a figure", "cannot\nchange anything", "cannot change anything"} {
			if i := strings.Index(p, earlier); i >= 0 && i > tool {
				t.Errorf("%s: %q comes after the tool instruction", locale, earlier)
			}
		}
		if !strings.Contains(p, "Never ask the shopkeeper a question back") {
			t.Errorf("%s: nothing stops it asking questions back", locale)
		}
	}
}

// A long prompt is what caused the failure, so its length is worth watching.
func TestPromptStaysShort(t *testing.T) {
	for _, locale := range []string{"en", "my"} {
		if n := len(SystemPromptFor(LanguageFor(locale))); n > 1000 {
			t.Errorf("%s prompt is %d chars; it crowded out tool calling last time it grew", locale, n)
		}
	}
}
