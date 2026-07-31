# Corner POS

A point-of-sale system for a single convenience store. One binary, one SQLite
file, no services to run and nothing to configure before the first sale.

```bash
go run ./cmd/pos
```

Then open <http://localhost:8080> and sign in with PIN **1234** (or username
`owner`, password `changeme`). Change both from **Settings → Staff** before the
shop opens.

A fresh database is seeded with a realistic convenience assortment — about 70
products with barcodes, categories, suppliers, and three weeks of trading — so
every screen has something to show on the first run. Set `POS_SKIP_SEED=1` to
start empty, or `POS_SEED_HISTORY=0` for the catalogue without the sales.

## What it does

**At the till**

- Barcode scanning, including pack barcodes that add several units per scan
- Quick-key grid of pinned favourites, plus type-ahead search by name or SKU
- Merge-on-rescan basket lines, quantity steppers, per-line price overrides
- Line and whole-basket discounts, by amount or percentage
- Open-price keys that prompt for an amount
- Age-restricted products that stop for an ID check, showing the cut-off date
- Split payment across cash, card, mobile, and anything else you configure
- Quick-cash buttons and live change due
- Hold and recall — park a basket, serve the next customer, pick it back up
- Print-ready receipts, reprintable from the sales history
- Loyalty customers attached at the till, earning points automatically

**Cash and staff**

- Shifts with an opening float, paid-in, paid-out, and safe-drop movements
- Close-down with expected versus counted cash and the over/short variance
- PIN sign-in for cashiers, password sign-in for managers and admins
- Three roles: cashier, manager (purchasing, reports, voids), admin (staff,
  settings)

**Stock**

- Every unit that moves is written to an inventory ledger you can replay
- Deliveries, manual corrections, waste write-offs, and physical stock counts
- Reorder levels with a low-stock badge in the sidebar
- Purchase orders pre-filled from what has fallen below its reorder level,
  received in full or in part, refreshing each product's cost from the invoice

**Insight**

- Live dashboard: today against yesterday, hour-by-hour trade, top sellers,
  what needs reordering
- Reports by product, category, cashier, payment method, tax rate, inventory
  valuation, dead stock, waste, and shift reconciliation
- CSV export of any report

## How it is built

| | |
|---|---|
| Language | Go 1.26, standard-library router |
| Database | SQLite via `modernc.org/sqlite` — pure Go, no cgo, no server |
| Frontend | htmx 2.0.10, served from the binary |
| Styling | One hand-written stylesheet, no build step |
| Dependencies | Two: the SQLite driver and `x/crypto` for bcrypt |

Templates and assets are embedded, so `go build ./cmd/pos` produces a single
file you can copy to the counter machine.

### Money

Every amount is an `int64` count of cents. Floating point never touches a price,
a total, or a tax figure. Rounding happens in exactly one place — `recalc` in
[internal/store/sales.go](internal/store/sales.go) — which recomputes a sale
from its lines and is the only writer of any derived amount.

A basket discount is spread across the lines in proportion to their value, with
the last line absorbing the rounding remainder, so the line totals always add up
to the basket total exactly. There is a test for it.

### Stock

Nothing changes `products.stock_qty` directly. Every movement goes through
`applyStock`, which updates the balance and appends a row to `stock_movements`
carrying the resulting balance. Replaying the ledger for a product always lands
on the number the product is currently carrying, which is also a test.

### The cart

A basket is a `sales` row with status `held`. The one with an empty `hold_label`
is the cashier's active basket; the rest are parked transactions. That means a
refresh, a crash, or a second browser tab never loses a customer's shopping, and
hold/recall falls out of the same mechanism.

### htmx

The shell — sidebar, topbar, scroll container — is rendered once. Navigation is
`hx-boost`ed and swaps only `#page`, with the sidebar refreshed out of band, so
the shell DOM (and its scroll position) is never rebuilt.

Scroll is remembered per URL: filtering a table, paging, or ringing up an item
never moves the page, a genuinely new page opens at the top, and going back
restores the exact offset you left. Back and forward re-fetch from the server
rather than replaying a cached snapshot, because a till must not show stale
stock.

The register uses one canonical cart render. The client targets `#cart-lines`
and pulls `#cart-summary`, `#cart-head-count`, and `#held-badge` out of the same
response with `hx-select-oob`, so a scan, a quantity change, and a discount all
share one server code path and land atomically.

Everything works without JavaScript beyond htmx itself: forms post normally,
pages render in full, and the app degrades to a plain server-rendered site.

## Configuration

All optional; the defaults suit a single shop on a counter machine.

| Variable | Default | Meaning |
|---|---|---|
| `POS_ADDR` | `:8080` | Listen address |
| `POS_DB` | `./data/pos.db` | SQLite file |
| `POS_DEV` | `false` | Reload templates from disk on each request |
| `POS_SECURE_COOKIES` | `false` | Set `Secure` on cookies (needs HTTPS) |
| `POS_SESSION_TTL` | `336h` | How long a sign-in lasts |
| `POS_ADMIN_USER` / `POS_ADMIN_PASSWORD` / `POS_ADMIN_PIN` | `owner` / `changeme` / `1234` | First-run credentials |
| `POS_SKIP_SEED` | unset | Start with an empty catalogue |
| `POS_SEED_HISTORY` | unset | Set to `0` for the catalogue without sales history |

Shop details, currency, tax rates, payment methods, receipt text, and whether
prices include tax are all edited in the app under **Settings**.

## Keyboard

| Key | Action |
|---|---|
| Type / scan | Goes straight to the scan box, wherever focus was |
| `F2` | Take payment |
| `F3` | Hold the basket |
| `F4` | Held sales |
| `F6` | Basket discount |
| `F8` | Clear the basket |
| `⌘K` / `Ctrl-K` | Product search |
| `Esc` | Close a dialog, or clear the search |

## Backing up

The database is one file. Stop the server and copy `data/pos.db` — or, while it
is running, use SQLite's own backup so you never catch a half-written page:

```bash
sqlite3 data/pos.db ".backup 'backup-$(date +%F).db'"
```

## Tests

```bash
go test ./...
```

The suite covers the parts where being wrong costs money: parsing and rendering
amounts, tax in both inclusive and exclusive modes, discount distribution,
payment validation, refunds and voids returning stock, shift reconciliation,
barcode resolution, purchase receiving, and that the reports reconcile with the
sales they summarise.
