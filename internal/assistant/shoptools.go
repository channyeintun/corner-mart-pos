package assistant

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/channyeintun/pos/internal/models"
	"github.com/channyeintun/pos/internal/money"
	"github.com/channyeintun/pos/internal/store"
)

// Reader is the slice of the store the assistant is allowed to see.
//
// This interface is the security boundary, and it is deliberately narrow. The
// assistant is handed something that can only read: there is no Checkout here,
// no AdjustStock, no Post. A model cannot call what it was never given, so the
// question "could it move money?" is answered by this type rather than by a
// prompt asking it nicely not to.
//
// Writes are not missing by oversight. An agent that can act on a ledger turns
// every prompt-injected product name and customer note into a way to move
// money. The assistant proposes in prose; a person does the doing, through the
// same screens and the same audit trail as always.
type Reader interface {
	IncomeStatementFor(ctx context.Context, from, to time.Time) (models.IncomeStatement, error)
	SalesByProduct(ctx context.Context, from, to time.Time, limit int) ([]store.GroupRow, error)
	SalesByCategory(ctx context.Context, from, to time.Time) ([]store.GroupRow, error)
	InventoryValuation(ctx context.Context) (store.InventoryValue, error)
	Products(ctx context.Context, f store.ProductFilter) ([]models.Product, error)
	DeadStock(ctx context.Context, since time.Time, limit int) ([]models.Product, error)
	ExpenseTotal(ctx context.Context, from, to time.Time) (money.Amount, error)
	SupplierInvoices(ctx context.Context, status string, supplierID int64, limit int) ([]models.SupplierInvoice, error)
	OutstandingPayables(ctx context.Context, today time.Time) (store.PayablesOwed, error)
	CheckLedger(ctx context.Context) (store.LedgerHealth, error)
	Settings(ctx context.Context) (store.Settings, error)
}

// ShopTools registers the read-only tools over a shop's data.
//
// Every tool returns prose, not JSON. A 2B model reasons better over a sentence
// than over a nested object, and the text it quotes back to the operator is
// then the text we wrote — which keeps the figures on screen the ones the
// database actually produced.
func ShopTools(r Reader, now func() time.Time) *Toolset {
	if now == nil {
		now = time.Now
	}
	ts := NewToolset()

	cur := func(ctx context.Context) string {
		s, err := r.Settings(ctx)
		if err != nil {
			return "$"
		}
		return s.Currency
	}

	ts.Add(Tool{
		Spec: ToolSpec{
			Name:        "sales_summary",
			Description: "Revenue, gross profit and margin for a period. Use this for questions about how the shop is trading.",
			Schema:      periodSchema(nil),
		},
		Run: func(ctx context.Context, args json.RawMessage) (string, error) {
			a := decode(args)
			from, to, label := period(a.Period, now())
			inc, err := r.IncomeStatementFor(ctx, from, to)
			if err != nil {
				return "", err
			}
			c := cur(ctx)
			return fmt.Sprintf(
				"For %s: revenue %s%s, cost of sales %s%s, gross profit %s%s (%.1f%% margin), "+
					"running costs %s%s, net profit %s%s.",
				label, c, inc.TotalRevenue, c, inc.CostOfSales, c, inc.GrossProfit,
				inc.GrossMarginPct(), c, inc.TotalExpense, c, inc.NetProfit), nil
		},
	})

	ts.Add(Tool{
		Spec: ToolSpec{
			Name:        "top_products",
			Description: "The best selling products in a period, by revenue.",
			Schema: periodSchema(map[string]any{
				"limit": map[string]any{"type": "integer", "description": "How many to return, 1-25. Default 10."},
			}),
		},
		Run: func(ctx context.Context, args json.RawMessage) (string, error) {
			a := decode(args)
			from, to, label := period(a.Period, now())
			rows, err := r.SalesByProduct(ctx, from, to, a.Limit)
			if err != nil {
				return "", err
			}
			if len(rows) == 0 {
				return "Nothing sold in " + label + ".", nil
			}
			c := cur(ctx)
			var b strings.Builder
			fmt.Fprintf(&b, "Best sellers for %s:\n", label)
			for i, row := range rows {
				fmt.Fprintf(&b, "%d. %s — %s%s revenue, %s%s profit, %g sold\n",
					i+1, row.Label, c, row.Revenue, c, row.Profit, row.Qty)
			}
			return b.String(), nil
		},
	})

	ts.Add(Tool{
		Spec: ToolSpec{
			Name:        "sales_by_category",
			Description: "How revenue splits across product categories in a period.",
			Schema:      periodSchema(nil),
		},
		Run: func(ctx context.Context, args json.RawMessage) (string, error) {
			a := decode(args)
			from, to, label := period(a.Period, now())
			rows, err := r.SalesByCategory(ctx, from, to)
			if err != nil {
				return "", err
			}
			if len(rows) == 0 {
				return "Nothing sold in " + label + ".", nil
			}
			c := cur(ctx)
			var b strings.Builder
			fmt.Fprintf(&b, "Revenue by category for %s:\n", label)
			for _, row := range rows {
				fmt.Fprintf(&b, "- %s: %s%s (%.1f%% of takings)\n", row.Label, c, row.Revenue, row.Share)
			}
			return b.String(), nil
		},
	})

	ts.Add(Tool{
		Spec: ToolSpec{
			Name:        "stock_overview",
			Description: "What stock is worth and how much of it is running low or has run out.",
			Schema:      map[string]any{"type": "object", "properties": map[string]any{}},
		},
		Run: func(ctx context.Context, _ json.RawMessage) (string, error) {
			v, err := r.InventoryValuation(ctx)
			if err != nil {
				return "", err
			}
			c := cur(ctx)
			return fmt.Sprintf(
				"Stock on hand is %g units across %d products, worth %s%s at cost and %s%s at retail. "+
					"%d products are at or below their reorder level and %d have run out.",
				v.Units, v.SKUs, c, v.AtCost, c, v.AtRetail, v.LowStock, v.OutOfStock), nil
		},
	})

	ts.Add(Tool{
		Spec: ToolSpec{
			Name:        "low_stock",
			Description: "Products at or below their reorder level, i.e. what needs buying.",
			Schema: map[string]any{"type": "object", "properties": map[string]any{
				"limit": map[string]any{"type": "integer", "description": "How many to return, 1-25. Default 10."},
			}},
		},
		Run: func(ctx context.Context, args json.RawMessage) (string, error) {
			a := decode(args)
			rows, err := r.Products(ctx, store.ProductFilter{Stock: "low", Limit: a.Limit})
			if err != nil {
				return "", err
			}
			if len(rows) == 0 {
				return "Nothing is below its reorder level.", nil
			}
			var b strings.Builder
			b.WriteString("At or below the reorder level:\n")
			for _, p := range rows {
				fmt.Fprintf(&b, "- %s (%s): %g %s on hand, reorder at %g, supplier %s\n",
					p.Name, p.SKU, p.StockQty, p.Unit, p.ReorderLevel,
					orNone(p.SupplierName))
			}
			return b.String(), nil
		},
	})

	ts.Add(Tool{
		Spec: ToolSpec{
			Name:        "find_product",
			Description: "Look up a product by name, SKU or barcode and report its price, cost, margin and stock.",
			Schema: map[string]any{"type": "object",
				"required": []string{"query"},
				"properties": map[string]any{
					"query": map[string]any{"type": "string", "description": "Part of a name, a SKU, or a barcode."},
				}},
		},
		Run: func(ctx context.Context, args json.RawMessage) (string, error) {
			a := decode(args)
			q := strings.TrimSpace(a.Query)
			if q == "" {
				return "Give me something to search for — part of a name, a SKU, or a barcode.", nil
			}
			rows, err := r.Products(ctx, store.ProductFilter{Search: q, Limit: 8})
			if err != nil {
				return "", err
			}
			if len(rows) == 0 {
				return fmt.Sprintf("Nothing in the catalogue matches %q.", q), nil
			}
			c := cur(ctx)
			var b strings.Builder
			for _, p := range rows {
				fmt.Fprintf(&b, "%s (%s): sells for %s%s, costs %s%s, margin %.1f%%, %g %s on hand.\n",
					p.Name, p.SKU, c, p.Price, c, p.Cost, p.MarginPct(), p.StockQty, p.Unit)
			}
			return b.String(), nil
		},
	})

	ts.Add(Tool{
		Spec: ToolSpec{
			Name:        "dead_stock",
			Description: "Products that have not sold recently and are tying up money on the shelf.",
			Schema: map[string]any{"type": "object", "properties": map[string]any{
				"limit": map[string]any{"type": "integer", "description": "How many to return, 1-25. Default 10."},
			}},
		},
		Run: func(ctx context.Context, args json.RawMessage) (string, error) {
			a := decode(args)
			rows, err := r.DeadStock(ctx, now().AddDate(0, 0, -30), a.Limit)
			if err != nil {
				return "", err
			}
			if len(rows) == 0 {
				return "Everything in the catalogue has sold in the last 30 days.", nil
			}
			c := cur(ctx)
			var b strings.Builder
			b.WriteString("Not sold in the last 30 days:\n")
			for _, p := range rows {
				fmt.Fprintf(&b, "- %s (%s): %g %s on hand, %s%s tied up at cost\n",
					p.Name, p.SKU, p.StockQty, p.Unit, c, p.Cost.Mul(p.StockQty))
			}
			return b.String(), nil
		},
	})

	ts.Add(Tool{
		Spec: ToolSpec{
			Name:        "money_owed",
			Description: "What the shop owes its suppliers, and what is overdue.",
			Schema:      map[string]any{"type": "object", "properties": map[string]any{}},
		},
		Run: func(ctx context.Context, _ json.RawMessage) (string, error) {
			// The totals come from SQL, not from summing the listing below.
			// The listing is capped; a total assembled from it would be short
			// for any shop past the cap and would not say so.
			owed, err := r.OutstandingPayables(ctx, now())
			if err != nil {
				return "", err
			}
			if owed.Count == 0 {
				return "Nothing is outstanding to suppliers.", nil
			}
			c := cur(ctx)
			var b strings.Builder
			fmt.Fprintf(&b, "Owed to suppliers: %s%s across %d invoices, of which %s%s on %d invoices is overdue.",
				c, owed.Total, owed.Count, c, owed.Overdue, owed.OverdueCount)

			const show = 20
			invoices, err := r.SupplierInvoices(ctx, "outstanding", 0, show)
			if err != nil {
				return "", err
			}
			if len(invoices) > 0 {
				b.WriteString("\nThe soonest due:\n")
			}
			for _, inv := range invoices {
				// DaysOverdue compares calendar dates and already treats an
				// invoice due today as not yet late.
				fmt.Fprintf(&b, "- %s to %s: %s%s outstanding, due %s%s\n",
					inv.InvoiceNo, inv.SupplierName, c, inv.Outstanding(),
					inv.DueOn.Format("2 Jan 2006"), ifLate(inv.DaysOverdue() > 0))
			}
			if owed.Count > len(invoices) {
				fmt.Fprintf(&b, "(%d more not listed; the totals above cover all of them.)\n",
					owed.Count-len(invoices))
			}
			return b.String(), nil
		},
	})

	ts.Add(Tool{
		Spec: ToolSpec{
			Name:        "expenses_total",
			Description: "What the shop spent on running costs in a period, excluding stock.",
			Schema:      periodSchema(nil),
		},
		Run: func(ctx context.Context, args json.RawMessage) (string, error) {
			a := decode(args)
			from, to, label := period(a.Period, now())
			// period() hands back a half-open window but ExpenseTotal's SQL is
			// inclusive at both ends, so the last day has to come off or the
			// next period's costs land in this one.
			total, err := r.ExpenseTotal(ctx, from, to.AddDate(0, 0, -1))
			if err != nil {
				return "", err
			}
			return fmt.Sprintf("Running costs for %s came to %s%s.", label, cur(ctx), total), nil
		},
	})

	ts.Add(Tool{
		Spec: ToolSpec{
			Name:        "books_health",
			Description: "Whether the accounts balance and whether stock agrees with its movements. Use this if asked whether the books are right.",
			Schema:      map[string]any{"type": "object", "properties": map[string]any{}},
		},
		Run: func(ctx context.Context, _ json.RawMessage) (string, error) {
			h, err := r.CheckLedger(ctx)
			if err != nil {
				return "", err
			}
			c := cur(ctx)
			var b strings.Builder
			// Compared, not asserted. Printing one side and calling it "both"
			// reports a broken ledger as a sound one, which is the single
			// worst thing this particular tool could do.
			if h.TotalDebits == h.TotalCredits {
				fmt.Fprintf(&b, "Debits and credits both total %s%s across %d journal entries. ",
					c, h.TotalDebits, h.EntryCount)
			} else {
				fmt.Fprintf(&b, "Debits total %s%s but credits total %s%s across %d journal entries — "+
					"a gap of %s%s, which should never happen and needs looking at. ",
					c, h.TotalDebits, c, h.TotalCredits, h.EntryCount,
					c, (h.TotalDebits - h.TotalCredits).Abs())
			}
			if len(h.UnbalancedIDs) == 0 {
				b.WriteString("No entry is unbalanced. ")
			} else {
				fmt.Fprintf(&b, "%d entries are unbalanced, which needs looking at. ", len(h.UnbalancedIDs))
			}
			if h.OrphanLines > 0 {
				fmt.Fprintf(&b, "%d journal lines belong to no entry at all. ", h.OrphanLines)
			}
			if h.EquationGap == 0 {
				b.WriteString("Assets equal liabilities plus equity exactly. ")
			} else {
				fmt.Fprintf(&b, "The accounting equation is out by %s%s. ", c, h.EquationGap)
			}
			if len(h.DriftingProducts) == 0 {
				b.WriteString("Every product's stock agrees with its movements.")
			} else {
				fmt.Fprintf(&b, "%d products carry a quantity that disagrees with their movements.",
					len(h.DriftingProducts))
			}
			if !h.OK() {
				b.WriteString(" Overall these books do not pass every check.")
			}
			return b.String(), nil
		},
	})

	return ts
}

func orNone(s string) string {
	if strings.TrimSpace(s) == "" {
		return "none set"
	}
	return s
}

func ifLate(late bool) string {
	if late {
		return " (overdue)"
	}
	return ""
}
