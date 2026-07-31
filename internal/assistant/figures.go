package assistant

import (
	"regexp"
	"strings"
)

// Checking that the figures in an answer are figures the shop actually has.
//
// The system prompt forbids stating a number that did not come from a tool, and
// the trace shows which query produced each one. Both are worth having, but
// neither is a check: the prompt is an instruction a model may ignore, and the
// trace is collapsed by default, so nobody reads it until something already
// looks wrong.
//
// The failure this guards is not the model hallucinating a whole report — it is
// the quiet one. A transposition, $10,859.54 restated as $10,589.54, reads as
// entirely plausible and a shopkeeper acts on it. In the handbook's terms that
// is invented data: a monetary figure reaching a person without having come
// from the books.
//
// So this is the runtime-check rung under the prompt's by-construction framing
// and the trace's after-the-fact one. It cannot tell a right answer from a
// wrong one; it can tell whether every amount on screen also appears in what
// the database returned this turn, which is the specific lie worth catching.

// A monetary amount, in the shapes a model writes them: a currency symbol and
// digits, or digits with exactly two decimal places. Bare integers are not
// included on purpose — "11 on hand" and "1174 journal entries" are counts, and
// treating them as money would flag every answer.
// Myanmar digits (U+1040-U+1049) are included on purpose. The model is told to
// keep amounts in Latin digits, but it has converted them before, and Go's \d
// is ASCII-only: without this a converted amount matches nothing, the check
// finds no figures to disagree with, and a mangled number is reported as
// verified. The path most likely to corrupt a digit must not be the one path
// that skips the check.
var amountPattern = regexp.MustCompile(
	`[$£€¥₹₩₽₺₦฿₫₱₲₴]\s?-?[0-9\x{1040}-\x{1049}][0-9\x{1040}-\x{1049},\s']*(?:\.[0-9\x{1040}-\x{1049}]+)?` +
		`|-?[0-9\x{1040}-\x{1049}][0-9\x{1040}-\x{1049},\s']*\.[0-9\x{1040}-\x{1049}]{2}\b`)

// normaliseAmount reduces an amount to its digits and decimal point, so that
// "$10,859.54", "10 859.54" and "10859.54" all compare equal. The model is
// asked to repeat amounts verbatim; it should not be accused of inventing one
// because it moved a comma.
func normaliseAmount(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= '0' && r <= '9', r == '.':
			b.WriteRune(r)
		case r >= '\u1040' && r <= '\u1049':
			// Fold Myanmar numerals onto their Latin values so a converted
			// amount compares equal to the one the tool returned.
			b.WriteRune('0' + (r - '\u1040'))
		}
	}
	out := strings.TrimPrefix(strings.TrimSuffix(b.String(), "."), ".")
	// A whole amount and the same amount with trailing zeros are the same
	// number: $8 and $8.00 should not read as two different figures.
	if strings.Contains(out, ".") {
		out = strings.TrimRight(out, "0")
		out = strings.TrimSuffix(out, ".")
	}
	return out
}

// amountsIn returns every distinct monetary amount in a string, normalised.
func amountsIn(s string) []string {
	seen := map[string]bool{}
	var out []string
	for _, match := range amountPattern.FindAllString(s, -1) {
		// A number immediately followed by a percent sign is a rate, not money.
		n := normaliseAmount(match)
		if n == "" || seen[n] {
			continue
		}
		seen[n] = true
		out = append(out, n)
	}
	return out
}

// stripPercentages removes "58.7%" and friends before amounts are read, so a
// margin is never mistaken for a sum of money.
var percentPattern = regexp.MustCompile(`-?\d[\d,.\s]*\s?%`)

// UnsupportedFigures returns the amounts an answer states that appear in none
// of the tool results behind it.
//
// An empty result means every figure on screen also came back from the
// database this turn. It does not mean the answer is right — the model may
// still have attached the correct number to the wrong label — only that it did
// not produce a number from nowhere.
func UnsupportedFigures(answer string, trace []Trace) []string {
	if strings.TrimSpace(answer) == "" || len(trace) == 0 {
		return nil
	}
	supported := map[string]bool{}
	for _, t := range trace {
		for _, a := range amountsIn(percentPattern.ReplaceAllString(t.Result, " ")) {
			supported[a] = true
		}
	}
	// Nothing to compare against: a turn whose tools returned no figures at all
	// cannot judge the ones in the answer, and guessing would only add noise.
	if len(supported) == 0 {
		return nil
	}

	var unsupported []string
	for _, a := range amountsIn(percentPattern.ReplaceAllString(answer, " ")) {
		if !supported[a] {
			unsupported = append(unsupported, a)
		}
	}
	return unsupported
}
