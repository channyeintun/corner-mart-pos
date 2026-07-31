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

**Accounting**

- Double-entry books that post themselves from the till
- Chart of accounts, journal, general ledger, trial balance
- Profit and loss, balance sheet
- Expenses booked against the chart of accounts
- Supplier invoices raised automatically when a delivery is received,
  payments allocated against them, payables aging
- Monthly period close that locks the books once you have reported them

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

Every amount is an `int64` count of cents, and every money column in the schema
is an INTEGER. Floating point never touches a price, a total, or a tax figure —
including at the edges:

- **Parsing reads the digits directly**, not via `ParseFloat`. `"1.005"` is
  really `1.00499999999999989` as a double and would round *down* to 1.00; read
  as digits it correctly becomes 1.01. Anything that is not an amount is
  refused rather than read as zero, so a typo can never quietly become a free
  item.
- **Percentages and tax are integer arithmetic.** A rate is basis points, and
  extracting tax from a tax-inclusive price is `gross × bp / (10000 + bp)` —
  computed exactly, rounded once at the end.
- **Whole quantities never touch a float at all.** Quantity is the one place a
  float is legitimate, because 0.35 kg of loose goods is a measurement; the
  product is rounded back to whole cents at that single boundary.

Rounding otherwise happens in exactly one place — `recalc` in
[internal/store/sales.go](internal/store/sales.go) — which recomputes a sale
from its lines and is the only writer of any derived amount.

A basket discount is spread across the lines in proportion to their value, with
the last line absorbing the rounding remainder, so the line totals always add up
to the basket total exactly. There is a test for it.

### Concurrency

Two tills, or one cashier double-clicking Pay, must not ring a sale twice. There
are no idempotency keys; the barrier is the state the operation is about to
change — a basket must still be *held* to be checked out, a line must still have
unrefunded units, an invoice must still have a balance outstanding. That only
works if the check and the write are one atomic step, so there are tests that
fire a dozen concurrent attempts at each and assert exactly one lands.

Writing those tests found a real bug. SQLite's default `BEGIN` is *deferred*:
the transaction starts as a reader and takes the write lock on its first write.
If two upgrade at once, one fails immediately with `SQLITE_BUSY` and
`busy_timeout` does **not** apply, because SQLite cannot safely make it wait.
Connections now open with `_txlock=immediate`, taking the write lock up front,
so concurrent tills queue for a few milliseconds instead of seeing "database is
locked".

### Stock

Nothing changes `products.stock_qty` directly. Every movement goes through
`applyStock`, which updates the balance and appends a row to `stock_movements`
carrying the resulting balance. Replaying the ledger for a product always lands
on the number the product is currently carrying, which is also a test.

### The books

Every shop operation posts a balanced journal entry in the same database
transaction as the operation itself, so the books and the till cannot end up
disagreeing about whether something happened. A sale debits the tender accounts
and cost of sales, credits revenue, tax, and inventory; receiving a delivery
debits inventory and credits payables; waste, counts, drawer movements, and the
variance found at shift close all have their own rules.

Four properties make the ledger worth trusting:

- **No balance is stored.** Every figure in every report is summed from the
  journal lines. There is no cached total that can quietly diverge from what
  actually happened.
- **Postings are immutable by construction.** SQLite triggers refuse `UPDATE`
  and `DELETE` on entries and lines, whatever the application tries. Voiding a
  sale does not erase its entry — it posts a linked reversing one, so the
  history still shows what happened and that it was undone.
- **An entry must balance to be written at all**, and must move money between
  at least two accounts. Minting money is a rejected insert, not a logic bug
  found later.
- **Value time and booking time are separate.** A correction or a backfilled
  entry still lands in the period it economically belongs to.

Closing a month locks it: nothing can be posted into it afterwards, including a
backdated correction, because it has already been reported to the outside
world. Corrections go into the current month, linked to what they fix.

**Accounting → Summary** runs a sweep every time you open it: debits against
credits, every entry individually, orphan lines, and the accounting equation.
Structure prevents most mistakes and the posting rules prevent the rest, but
only a periodic sweep catches a bug that already shipped.

If you turn accounting on with trading already in the system, the ledger is
backfilled once from the records you already have — stock movements, sales,
refunds — each posted at the date it actually happened.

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

On the accounting side it checks that unbalanced, one-sided, negative, and
unknown-account postings are all refused; that posted entries genuinely cannot
be amended or deleted even from outside the application; that a reversal leaves
the original in place, links back to it, and nets to zero; that a closed period
refuses backdated posting; and that after every operation — sale, discount,
split tender, refund, void, waste, count, goods receipt, supplier payment,
expense, shift variance — the books still balance and the accounting equation
still holds.
