package assistant

import (
	"reflect"
	"testing"
)

// The figure this guard exists for: a transposition that reads as plausible.
func TestCatchesATransposedAmount(t *testing.T) {
	trace := []Trace{{Tool: "sales_summary",
		Result: "For this month: revenue $10,859.54, gross profit $6,377.92 (58.7% margin)."}}

	ok := UnsupportedFigures("Revenue was $10,859.54 and gross profit $6,377.92.", trace)
	if len(ok) != 0 {
		t.Errorf("a faithful answer was flagged: %v", ok)
	}

	bad := UnsupportedFigures("Revenue was $10,589.54 and gross profit $6,377.92.", trace)
	if !reflect.DeepEqual(bad, []string{"10589.54"}) {
		t.Errorf("transposition not caught: %v", bad)
	}
}

// The model is told to repeat amounts verbatim, but it should not be accused of
// inventing one because it moved a separator.
func TestFormattingDifferencesAreNotInventions(t *testing.T) {
	trace := []Trace{{Result: "revenue $10,859.54 and $8.00 in fees"}}
	for _, answer := range []string{
		"Revenue was $10859.54 and fees $8.00.",
		"Revenue was 10,859.54 and fees 8.00.",
		"Revenue was $10 859.54 and fees $8.",
	} {
		if got := UnsupportedFigures(answer, trace); len(got) != 0 {
			t.Errorf("%q flagged %v", answer, got)
		}
	}
}

// Counts and percentages are not money, and treating them as money would flag
// almost every answer.
func TestCountsAndPercentagesAreNotAmounts(t *testing.T) {
	trace := []Trace{{Result: "revenue $412.00 across 1174 journal entries, 58.7% margin"}}
	answer := "Revenue was $412.00 across 1174 entries at a 58.7% margin, with 11 items on hand and 6 low."
	if got := UnsupportedFigures(answer, trace); len(got) != 0 {
		t.Errorf("counts or percentages read as money: %v", got)
	}
}

// A margin the tool reported as a percentage must not license an amount of the
// same digits appearing as money.
func TestAPercentageDoesNotSupportAnAmount(t *testing.T) {
	trace := []Trace{{Result: "gross profit $6,377.92 (58.7% margin)"}}
	got := UnsupportedFigures("Running costs were $58.70.", trace)
	if len(got) != 1 || got[0] != "58.7" {
		t.Errorf("a percentage was accepted as support for an amount: %v", got)
	}
}

func TestNoTraceMeansNoJudgement(t *testing.T) {
	// Nothing to compare against: staying quiet beats inventing a warning.
	if got := UnsupportedFigures("Revenue was $10.00.", nil); got != nil {
		t.Errorf("judged an answer with no tool results: %v", got)
	}
	if got := UnsupportedFigures("Revenue was $10.00.", []Trace{{Result: "no sales in this period"}}); got != nil {
		t.Errorf("judged against a tool result with no figures in it: %v", got)
	}
}

func TestEmptyAnswerIsNotFlagged(t *testing.T) {
	if got := UnsupportedFigures("", []Trace{{Result: "revenue $10.00"}}); got != nil {
		t.Errorf("empty answer flagged: %v", got)
	}
}

// Several tools in one turn: an amount from any of them is supported.
func TestAmountsFromAnyToolCount(t *testing.T) {
	trace := []Trace{
		{Tool: "sales_summary", Result: "revenue $412.00"},
		{Tool: "money_owed", Result: "owed $1,204.50 in total"},
	}
	if got := UnsupportedFigures("You took $412.00 and owe $1,204.50.", trace); len(got) != 0 {
		t.Errorf("flagged %v", got)
	}
}

// A figure the model derived itself is exactly what should be flagged: it did
// not come from the books, however reasonable the arithmetic looks.
func TestADerivedFigureIsFlagged(t *testing.T) {
	trace := []Trace{{Result: "revenue $700.00 for the last 7 days"}}
	got := UnsupportedFigures("That is $700.00 over the week, about $100.00 a day.", trace)
	if len(got) != 1 || got[0] != "100" {
		t.Errorf("derived figure not flagged: %v", got)
	}
}

func TestNonLatinCurrencyAndBurmeseText(t *testing.T) {
	trace := []Trace{{Result: "For this month: revenue $10,859.54, net profit $6,377.92."}}
	answer := "ဤလအတွက် ဝင်ငွေမှာ $10,859.54 ဖြစ်ပြီး အသားတင်အမြတ်မှာ $6,377.92 ဖြစ်ပါသည်။"
	if got := UnsupportedFigures(answer, trace); len(got) != 0 {
		t.Errorf("a faithful Burmese answer was flagged: %v", got)
	}
}

func TestNegativeAmountsAreCompared(t *testing.T) {
	trace := []Trace{{Result: "stock value $-1.88 for that line"}}
	if got := UnsupportedFigures("It is carrying $-1.88.", trace); len(got) != 0 {
		t.Errorf("negative amount flagged: %v", got)
	}
}

// The model is told to keep amounts in Latin digits, and it has converted them
// to Myanmar numerals anyway. Go's \d is ASCII-only, so before this was handled
// a converted answer matched no amounts at all — and an answer with no amounts
// to check was reported as verified. The path most likely to mangle a digit was
// the one path that skipped the check.
func TestMyanmarNumeralsAreCheckedNotSkipped(t *testing.T) {
	trace := []Trace{{Result: "For this month: revenue $10,859.54, net profit $6,377.92."}}

	// Converted but faithful: folds onto the same number, so not flagged.
	faithful := "ဤလအတွက် ဝင်ငွေမှာ $၁၀,၈၅၉.၅၄ ဖြစ်ပါသည်။"
	if got := UnsupportedFigures(faithful, trace); len(got) != 0 {
		t.Errorf("a faithful answer in Myanmar numerals was flagged: %v", got)
	}

	// Converted and mangled: must still be caught.
	mangled := "ဤလအတွက် ဝင်ငွေမှာ $၁၀,၅၈၉.၅၄ ဖြစ်ပါသည်။"
	got := UnsupportedFigures(mangled, trace)
	if len(got) != 1 || got[0] != "10589.54" {
		t.Errorf("a mangled Myanmar-numeral amount slipped through: %v", got)
	}
}

func TestMyanmarNumeralsFoldToLatin(t *testing.T) {
	if got := normaliseAmount("၁၀,၈၅၉.၅၄"); got != "10859.54" {
		t.Errorf("normaliseAmount = %q, want 10859.54", got)
	}
	if got := normaliseAmount("$၈.၀၀"); got != "8" {
		t.Errorf("normaliseAmount = %q, want 8", got)
	}
}
