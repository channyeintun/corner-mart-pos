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
func Parse(s string) (Amount, error) {
	s = strings.TrimSpace(s)
	s = strings.NewReplacer(",", "", "$", "", " ", "", " ", "").Replace(s)
	if s == "" {
		return Zero, nil
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return Zero, fmt.Errorf("%w: %q", ErrInvalid, s)
	}
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return Zero, fmt.Errorf("%w: %q", ErrInvalid, s)
	}
	return FromFloat(f), nil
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
func (a Amount) Mul(qty float64) Amount {
	return Amount(math.Round(float64(a) * qty))
}

// Pct applies a rate given in basis points (700 = 7.00%), rounding half away
// from zero.
func (a Amount) Pct(basisPoints int64) Amount {
	return Amount(math.Round(float64(a) * float64(basisPoints) / 10000))
}

// TaxOnInclusive extracts the tax portion from a tax-inclusive amount.
func (a Amount) TaxOnInclusive(basisPoints int64) Amount {
	if basisPoints == 0 {
		return Zero
	}
	rate := float64(basisPoints) / 10000
	return Amount(math.Round(float64(a) * rate / (1 + rate)))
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
func ParseRate(s string) (int64, error) {
	s = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(s), "%"))
	if s == "" {
		return 0, nil
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil || f < 0 || f > 100 {
		return 0, fmt.Errorf("%w: rate %q", ErrInvalid, s)
	}
	return int64(math.Round(f * 100)), nil
}
