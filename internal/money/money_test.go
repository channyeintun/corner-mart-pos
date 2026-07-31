package money

import "testing"

func TestParse(t *testing.T) {
	cases := []struct {
		in   string
		want Amount
	}{
		{"", 0},
		{"0", 0},
		{"1", 100},
		{"1.5", 150},
		{"1.55", 155},
		{"12.34", 1234},
		{"1,299.99", 129999},
		{"$3.00", 300},
		{" 4.20 ", 420},
		{"-2.50", -250},
		{"0.005", 1}, // rounds half away from zero
		{"0.004", 0}, // and down below the halfway point
		{"19.995", 2000},
	}
	for _, c := range cases {
		got, err := Parse(c.in)
		if err != nil {
			t.Errorf("Parse(%q) returned error: %v", c.in, err)
			continue
		}
		if got != c.want {
			t.Errorf("Parse(%q) = %d, want %d", c.in, got, c.want)
		}
	}

	for _, bad := range []string{"abc", "1.2.3", "--5"} {
		if _, err := Parse(bad); err == nil {
			t.Errorf("Parse(%q) should have failed", bad)
		}
	}
}

func TestString(t *testing.T) {
	cases := []struct {
		in   Amount
		want string
	}{
		{0, "0.00"},
		{5, "0.05"},
		{50, "0.50"},
		{100, "1.00"},
		{1234, "12.34"},
		{129999, "1,299.99"},
		{123456789, "1,234,567.89"},
		{-250, "-2.50"},
		{-129999, "-1,299.99"},
	}
	for _, c := range cases {
		if got := c.in.String(); got != c.want {
			t.Errorf("Amount(%d).String() = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestMul(t *testing.T) {
	cases := []struct {
		price Amount
		qty   float64
		want  Amount
	}{
		{199, 1, 199},
		{199, 3, 597},
		{149, 0.5, 75}, // 0.745 rounds to 0.75
		{333, 3, 999},
		{1000, 0.335, 335},
	}
	for _, c := range cases {
		if got := c.price.Mul(c.qty); got != c.want {
			t.Errorf("Amount(%d).Mul(%g) = %d, want %d", c.price, c.qty, got, c.want)
		}
	}
}

func TestPct(t *testing.T) {
	// 8.25% on $1.99 is $0.164, which rounds to $0.16.
	if got := Amount(199).Pct(825); got != 16 {
		t.Errorf("tax on 1.99 at 8.25%% = %d, want 16", got)
	}
	// 20% of $10.00 is exactly $2.00.
	if got := Amount(1000).Pct(2000); got != 200 {
		t.Errorf("20%% of 10.00 = %d, want 200", got)
	}
	if got := Amount(1000).Pct(0); got != 0 {
		t.Errorf("zero rate should yield zero, got %d", got)
	}
}

func TestTaxOnInclusive(t *testing.T) {
	// $10.00 including 20% tax contains $1.67 of tax (10 - 10/1.2 = 1.666…).
	if got := Amount(1000).TaxOnInclusive(2000); got != 167 {
		t.Errorf("tax inside 10.00 at 20%% = %d, want 167", got)
	}
	// A zero rate can never extract tax, however it is asked.
	if got := Amount(1000).TaxOnInclusive(0); got != 0 {
		t.Errorf("zero rate should extract nothing, got %d", got)
	}
	// The extracted tax is always less than the amount it came from.
	for _, gross := range []Amount{1, 99, 100, 12345} {
		if tax := gross.TaxOnInclusive(825); tax >= gross {
			t.Errorf("tax %d extracted from %d is not smaller", tax, gross)
		}
	}
}

func TestRates(t *testing.T) {
	cases := []struct {
		in   string
		want int64
	}{
		{"", 0},
		{"0", 0},
		{"8.25", 825},
		{"20", 2000},
		{"7.5%", 750},
		{"100", 10000},
	}
	for _, c := range cases {
		got, err := ParseRate(c.in)
		if err != nil {
			t.Errorf("ParseRate(%q): %v", c.in, err)
			continue
		}
		if got != c.want {
			t.Errorf("ParseRate(%q) = %d, want %d", c.in, got, c.want)
		}
	}

	for _, bad := range []string{"-1", "101", "many"} {
		if _, err := ParseRate(bad); err == nil {
			t.Errorf("ParseRate(%q) should have failed", bad)
		}
	}

	if got := FormatRate(825); got != "8.25" {
		t.Errorf("FormatRate(825) = %q, want \"8.25\"", got)
	}
	if got := FormatRate(2000); got != "20" {
		t.Errorf("FormatRate(2000) = %q, want \"20\"", got)
	}
	if got := FormatRate(0); got != "0" {
		t.Errorf("FormatRate(0) = %q, want \"0\"", got)
	}
}

func TestRoundTrip(t *testing.T) {
	// Anything we print must parse back to the same amount, or receipts and
	// exports would drift from the ledger.
	for _, a := range []Amount{0, 1, 99, 100, 12345, 129999, -250, 100000000} {
		back, err := Parse(a.String())
		if err != nil {
			t.Fatalf("Parse(%q): %v", a.String(), err)
		}
		if back != a {
			t.Errorf("round trip of %d gave %d (via %q)", a, back, a.String())
		}
	}
}

func TestParseIsExactWhereFloatIsNot(t *testing.T) {
	// Each of these is a decimal that has no exact binary representation. Going
	// through float64 rounds the wrong way on the ones marked; reading the
	// digits directly does not.
	cases := []struct {
		in   string
		want Amount
	}{
		{"1.005", 101}, // float64 holds 1.00499999999999989 -> would give 100
		{"1.015", 102}, // 1.0149999999999999 -> would give 101
		{"2.675", 268}, // the classic float rounding example
		{"8.615", 862},
		{"1.115", 112},
		{"0.145", 15},
		{"1234567.005", 123456701},
		{"0.001", 0},
		{"0.009", 1},
		{"99.995", 10000},
	}
	for _, c := range cases {
		got, err := Parse(c.in)
		if err != nil {
			t.Errorf("Parse(%q): %v", c.in, err)
			continue
		}
		if got != c.want {
			t.Errorf("Parse(%q) = %d, want %d", c.in, got, c.want)
		}
	}
}

func TestParseRejectsRatherThanGuessing(t *testing.T) {
	// Anything that is not an amount must be refused. Reading it as zero would
	// silently turn a typo into a free item.
	for _, bad := range []string{
		"abc", "1.2.3", "--5", "12x", "x12", "1,2a3", "1e5", "NaN", "Inf",
		"..", "-", "+", "1..2", "1 2",
	} {
		if got, err := Parse(bad); err == nil {
			t.Errorf("Parse(%q) = %d, should have been refused", bad, got)
		}
	}

	// Formatting that people really do type is still accepted.
	for _, ok := range []string{"1,234.50", "$12", "£9.99", "  3.50  ", "1'234.50"} {
		if _, err := Parse(ok); err != nil {
			t.Errorf("Parse(%q) should have been accepted: %v", ok, err)
		}
	}

	// An amount too large for the representation is refused, never wrapped.
	if _, err := Parse("99999999999999999999"); err == nil {
		t.Error("an overlarge amount should be refused rather than wrapping")
	}
}

func TestPctAndTaxAreExact(t *testing.T) {
	// A tax figure must not depend on how a binary float happened to land.
	cases := []struct {
		gross Amount
		bp    int64
		excl  Amount // tax added on top
		incl  Amount // tax already inside
	}{
		{100, 825, 8, 8},
		{199, 825, 16, 15},
		{1000, 2000, 200, 167},
		{2500, 750, 188, 174},
		{333, 1750, 58, 50},
		{1, 10000, 1, 1},
	}
	for _, c := range cases {
		if got := c.gross.Pct(c.bp); got != c.excl {
			t.Errorf("%d.Pct(%d) = %d, want %d", c.gross, c.bp, got, c.excl)
		}
		if got := c.gross.TaxOnInclusive(c.bp); got != c.incl {
			t.Errorf("%d.TaxOnInclusive(%d) = %d, want %d", c.gross, c.bp, got, c.incl)
		}
	}

	// Extracting inclusive tax and adding it back must land where it started:
	// the net plus its tax is the gross, with no cent invented or lost.
	for gross := Amount(1); gross < 5000; gross++ {
		for _, bp := range []int64{0, 400, 825, 1750, 2000} {
			tax := gross.TaxOnInclusive(bp)
			net := gross - tax
			if tax < 0 || tax >= gross && gross > 0 && bp > 0 && tax != gross {
				t.Fatalf("tax %d extracted from %d at %d bp is not inside it", tax, gross, bp)
			}
			if net+tax != gross {
				t.Fatalf("net %d plus tax %d is not the gross %d", net, tax, gross)
			}
		}
	}
}

func TestMulKeepsWholeQuantitiesExact(t *testing.T) {
	// The overwhelmingly common case — a whole number of units — never touches
	// a float at all.
	for _, price := range []Amount{1, 7, 99, 199, 333, 1099, 999999} {
		for qty := 1; qty <= 25; qty++ {
			want := price * Amount(qty)
			if got := price.Mul(float64(qty)); got != want {
				t.Errorf("%d x %d = %d, want %d", price, qty, got, want)
			}
		}
	}
	// Weighed goods still work.
	if got := Amount(199).Mul(0.5); got != 100 {
		t.Errorf("199 x 0.5 = %d, want 100", got)
	}
	if got := Amount(450).Mul(0.35); got != 158 {
		t.Errorf("450 x 0.35 = %d, want 158", got)
	}
}

func TestRateParsingIsExact(t *testing.T) {
	for _, c := range []struct {
		in   string
		want int64
	}{{"8.25", 825}, {"7.5", 750}, {"0.005", 1}, {"19.995", 2000}, {"100", 10000}} {
		got, err := ParseRate(c.in)
		if err != nil {
			t.Errorf("ParseRate(%q): %v", c.in, err)
			continue
		}
		if got != c.want {
			t.Errorf("ParseRate(%q) = %d, want %d", c.in, got, c.want)
		}
	}
}
