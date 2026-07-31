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
