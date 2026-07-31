package store

import (
	"testing"
	"time"

	"github.com/channyeintun/pos/internal/models"
	"github.com/channyeintun/pos/internal/money"
)

// OutstandingPayables is what the assistant reports as supplier debt, and it
// replaced summing a capped page of invoices in Go. These pin the two bugs that
// approach had: a part-paid invoice vanishing from the total, and an invoice
// due today counted as overdue.
func TestOutstandingPayables(t *testing.T) {
	s, ctx := newTestStore(t)
	user := testUser(t, s, ctx)
	supplierID, err := s.SaveSupplier(ctx, models.Supplier{Name: "Metro", IsActive: true})
	if err != nil {
		t.Fatalf("supplier: %v", err)
	}

	today := time.Now()
	raise := func(total money.Amount, due time.Time) models.SupplierInvoice {
		t.Helper()
		inv, err := s.CreateSupplierInvoice(ctx, supplierID, total, today, due, "", "", user.ID)
		if err != nil {
			t.Fatalf("raise invoice: %v", err)
		}
		return inv
	}

	// Due tomorrow, untouched.
	raise(10000, today.AddDate(0, 0, 1))
	// Due today — the boundary. Not overdue until tomorrow.
	raise(2000, today)
	// Genuinely late.
	raise(500, today.AddDate(0, 0, -3))
	// Part paid: 8000 of a 20000 invoice, leaving 12000 owed.
	partial := raise(20000, today.AddDate(0, 0, 5))
	if err := s.PaySupplierInvoice(ctx, partial.ID, 8000, "cash", "", today, user.ID); err != nil {
		t.Fatalf("part payment: %v", err)
	}

	owed, err := s.OutstandingPayables(ctx, today)
	if err != nil {
		t.Fatalf("OutstandingPayables: %v", err)
	}

	// 10000 + 2000 + 500 + 12000. A part-paid invoice is still a debt; leaving
	// it out was the bug.
	if want := money.Amount(24500); owed.Total != want {
		t.Errorf("total = %s, want %s", owed.Total, want)
	}
	if owed.Count != 4 {
		t.Errorf("count = %d, want 4 (part_paid included)", owed.Count)
	}
	// Only the one due three days ago.
	if want := money.Amount(500); owed.Overdue != want {
		t.Errorf("overdue = %s, want %s — an invoice due today is not late yet", owed.Overdue, want)
	}
	if owed.OverdueCount != 1 {
		t.Errorf("overdue count = %d, want 1", owed.OverdueCount)
	}
}

// The whole point of the SQL aggregate: the total must not depend on how many
// rows a listing happens to return.
func TestOutstandingPayablesIsNotACappedSum(t *testing.T) {
	s, ctx := newTestStore(t)
	user := testUser(t, s, ctx)
	supplierID, err := s.SaveSupplier(ctx, models.Supplier{Name: "Metro", IsActive: true})
	if err != nil {
		t.Fatalf("supplier: %v", err)
	}
	today := time.Now()
	const n = 60 // more than the 50 the old code listed
	for i := 0; i < n; i++ {
		if _, err := s.CreateSupplierInvoice(ctx, supplierID, 100, today,
			today.AddDate(0, 0, i+1), "", "", user.ID); err != nil {
			t.Fatalf("invoice %d: %v", i, err)
		}
	}
	owed, err := s.OutstandingPayables(ctx, today)
	if err != nil {
		t.Fatalf("OutstandingPayables: %v", err)
	}
	if want := money.Amount(n * 100); owed.Total != want {
		t.Errorf("total = %s, want %s — the total must cover every invoice, not a page", owed.Total, want)
	}
	if owed.Count != n {
		t.Errorf("count = %d, want %d", owed.Count, n)
	}
}

// A paid invoice is not a debt.
func TestOutstandingPayablesExcludesSettled(t *testing.T) {
	s, ctx := newTestStore(t)
	user := testUser(t, s, ctx)
	supplierID, _ := s.SaveSupplier(ctx, models.Supplier{Name: "Metro", IsActive: true})
	today := time.Now()
	inv, err := s.CreateSupplierInvoice(ctx, supplierID, 5000, today, today, "", "", user.ID)
	if err != nil {
		t.Fatalf("invoice: %v", err)
	}
	if err := s.PaySupplierInvoice(ctx, inv.ID, 5000, "cash", "", today, user.ID); err != nil {
		t.Fatalf("pay: %v", err)
	}
	owed, err := s.OutstandingPayables(ctx, today)
	if err != nil {
		t.Fatalf("OutstandingPayables: %v", err)
	}
	if owed.Total != 0 || owed.Count != 0 {
		t.Errorf("a fully paid invoice is still counted: %+v", owed)
	}
}
