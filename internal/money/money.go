// Package money handles monetary amounts as integer minor units (cents).
//
// Floating point is never used for money. Every amount in the system is an
// int64 count of the currency's smallest unit. Rounding is explicit and
// happens in exactly one place: Round.
package money

import (
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
)

// Amount is a monetary value in minor units (e.g. cents).
type Amount int64

// Zero is the additive identity.
const Zero Amount = 0

// ErrInvalid is returned when a string cannot be parsed as an amount.
var ErrInvalid = errors.New("money: invalid amount")

// Parse reads a human-entered decimal string ("12.50", "1,299.99", "$3") into
// an Amount. Empty input is Zero. Values are rounded half away from zero.
//
// The digits are read directly rather than through a float. Going via float64
// would make the result depend on whether the decimal happens to be
// representable in binary: "1.005" is really 1.00499999999999989 as a double
// and would round down to 1.00 instead of up to 1.01.
func Parse(s string) (Amount, error) {
	raw := s
	s = strings.Map(keepAmountRune, strings.TrimSpace(s))
	if s == "" {
		return Zero, nil
	}

	neg := false
	switch s[0] {
	case '-':
		neg, s = true, s[1:]
	case '+':
		s = s[1:]
	}

	whole, frac, _ := strings.Cut(s, ".")
	if whole == "" && frac == "" {
		return Zero, fmt.Errorf("%w: %q", ErrInvalid, raw)
	}
	if strings.Contains(frac, ".") {
		return Zero, fmt.Errorf("%w: %q", ErrInvalid, raw)
	}

	units, err := digits(whole)
	if err != nil {
		return Zero, fmt.Errorf("%w: %q", ErrInvalid, raw)
	}
	if _, err := digits(frac); err != nil {
		return Zero, fmt.Errorf("%w: %q", ErrInvalid, raw)
	}

	// Keep two decimals, rounding on the third.
	cents, err := digits((frac + "00")[:2])
	if err != nil {
		return Zero, fmt.Errorf("%w: %q", ErrInvalid, raw)
	}
	if len(frac) > 2 && frac[2] >= '5' {
		cents++
	}

	// 92,233,720,368,547,758.07 is the largest amount an int64 of cents holds.
	if units > (math.MaxInt64-cents)/100 {
		return Zero, fmt.Errorf("%w: %q is too large to hold", ErrInvalid, raw)
	}
	total := units*100 + cents
	if neg {
		total = -total
	}
	return Amount(total), nil
}

// keepAmountRune drops only the formatting people legitimately type into a
// money field: currency symbols and thousands separators. Everything else is
// kept so that it reaches the digit check and is refused — silently reading
// "abc" as zero, or "1 2" as twelve, would be far worse than refusing them.
func keepAmountRune(r rune) rune {
	switch r {
	case ',', '\'', '_',
		'$', '£', '€', '¥', '₹', '₩', '₽', '₺', '₦', '฿', '₫', '₱', '₲', '₴':
		return -1
	}
	return r
}

// digits reads a run of decimal digits, rejecting anything else and refusing
// to wrap around on overflow.
func digits(s string) (int64, error) {
	var n int64
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c < '0' || c > '9' {
			return 0, ErrInvalid
		}
		if n > (math.MaxInt64-int64(c-'0'))/10 {
			return 0, ErrInvalid
		}
		n = n*10 + int64(c-'0')
	}
	return n, nil
}

// MustParse is Parse that returns Zero on error. Use only for trusted literals.
func MustParse(s string) Amount {
	a, err := Parse(s)
	if err != nil {
		return Zero
	}
	return a
}

// FromFloat converts a major-unit float to minor units, rounding half away
// from zero. Only for parsing user input at the edge of the system.
func FromFloat(f float64) Amount {
	return Amount(math.Round(f * 100))
}

// Float returns the amount in major units. Only for display and export.
func (a Amount) Float() float64 { return float64(a) / 100 }

// String renders the amount with two decimal places and no currency symbol.
func (a Amount) String() string {
	neg := a < 0
	v := int64(a)
	if neg {
		v = -v
	}
	major, minor := v/100, v%100
	var b strings.Builder
	if neg {
		b.WriteByte('-')
	}
	b.WriteString(group(major))
	b.WriteByte('.')
	if minor < 10 {
		b.WriteByte('0')
	}
	b.WriteString(strconv.FormatInt(minor, 10))
	return b.String()
}

// group inserts thousands separators into a non-negative integer string.
func group(v int64) string {
	s := strconv.FormatInt(v, 10)
	if len(s) <= 3 {
		return s
	}
	var b strings.Builder
	lead := len(s) % 3
	if lead > 0 {
		b.WriteString(s[:lead])
	}
	for i := lead; i < len(s); i += 3 {
		if b.Len() > 0 {
			b.WriteByte(',')
		}
		b.WriteString(s[i : i+3])
	}
	return b.String()
}

// Mul multiplies the amount by a quantity, rounding half away from zero.
//
// Quantity is the one place a float legitimately appears: 0.35 kg of loose
// goods is a measurement, not an amount of money. The product is rounded back
// to whole cents here, which is the single boundary where that happens.
func (a Amount) Mul(qty float64) Amount {
	if qty == math.Trunc(qty) && math.Abs(qty) < 1e9 {
		// Whole quantities — nearly every sale — stay in exact integer maths.
		return Amount(int64(a) * int64(qty))
	}
	return Amount(math.Round(float64(a) * qty))
}

// divRound divides two integers, rounding half away from zero. Every
// percentage in the system goes through it, so the rounding rule is stated
// once rather than reimplemented per caller.
func divRound(n, d int64) int64 {
	if d == 0 {
		return 0
	}
	if d < 0 {
		n, d = -n, -d
	}
	if n >= 0 {
		return (n + d/2) / d
	}
	return -((-n + d/2) / d)
}

// Pct applies a rate given in basis points (700 = 7.00%), rounding half away
// from zero. Integer arithmetic throughout: a tax figure must not depend on
// how a binary float happened to land.
func (a Amount) Pct(basisPoints int64) Amount {
	return Amount(divRound(int64(a)*basisPoints, 10000))
}

// TaxOnInclusive extracts the tax portion from a tax-inclusive amount.
//
// tax = gross * rate / (1 + rate), which in basis points is
// gross * bp / (10000 + bp) — computed exactly, with one rounding at the end.
func (a Amount) TaxOnInclusive(basisPoints int64) Amount {
	if basisPoints == 0 {
		return Zero
	}
	return Amount(divRound(int64(a)*basisPoints, 10000+basisPoints))
}

// Abs returns the magnitude of the amount.
func (a Amount) Abs() Amount {
	if a < 0 {
		return -a
	}
	return a
}

// FormatRate renders basis points as a percentage string ("7.5").
func FormatRate(basisPoints int64) string {
	s := strconv.FormatFloat(float64(basisPoints)/100, 'f', 2, 64)
	s = strings.TrimRight(s, "0")
	return strings.TrimSuffix(s, ".")
}

// ParseRate reads a percentage string ("7.5", "7.5%") into basis points.
// A rate is two decimal places of percent, so it parses exactly like an amount.
func ParseRate(s string) (int64, error) {
	trimmed := strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(s), "%"))
	if trimmed == "" {
		return 0, nil
	}
	bp, err := Parse(trimmed)
	if err != nil || bp < 0 || bp > 10000 {
		return 0, fmt.Errorf("%w: rate %q", ErrInvalid, s)
	}
	return int64(bp), nil
}

// Plain renders the amount with two decimals and no thousands separators, for
// a form field or an export that will be parsed back. String is for reading;
// this is for round-tripping.
func (a Amount) Plain() string {
	neg := a < 0
	v := int64(a)
	if neg {
		v = -v
	}
	major, minor := v/100, v%100
	var b strings.Builder
	if neg {
		b.WriteByte('-')
	}
	b.WriteString(strconv.FormatInt(major, 10))
	b.WriteByte('.')
	if minor < 10 {
		b.WriteByte('0')
	}
	b.WriteString(strconv.FormatInt(minor, 10))
	return b.String()
}
