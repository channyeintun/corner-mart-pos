# Corner Mart POS

A point-of-sale system for a single convenience store. One binary, one SQLite
file, no services to run and nothing to configure before the first sale.

The interface is available in **English and Burmese (မြန်မာ)** — see
[Languages](#languages).

```bash
go run ./cmd/pos
```

Open <http://localhost:8080> and sign in with PIN **1234** (or username `owner`,
password `changeme`). Change both from **Settings → Staff** before the shop
opens.

A fresh database seeds itself with a realistic convenience assortment — around
70 products with barcodes, categories, and suppliers, plus three weeks of
trading — so every screen has something to show on the first run. Set
`POS_SKIP_SEED=1` to start empty, or `POS_SEED_HISTORY=0` for the catalogue
without the sales.

Every screenshot below is of the running application with that seed data.

---

## Contents

- [At the till](#at-the-till) · [Cash and shifts](#cash-and-shifts) · [Stock](#stock)
- [Buying](#buying) · [Pricing and promotions](#pricing-and-promotions)
- [Sales history](#sales-history) · [Insight](#insight)
- [Accounting](#accounting) · [Setup](#setup) · [Assistant](#assistant) · [Languages](#languages)
- [How it is built](#how-it-is-built) · [Configuration](#configuration) · [Tests](#tests)

---

## Signing in

![The sign-in screen: a numeric PIN pad](docs/screenshots/login.png)

Cashiers sign in with a PIN on a keypad built for a touchscreen — no keyboard,
no username to remember. It submits as soon as a complete PIN is entered.
Managers and admins can switch to a username and password instead. The dots
above the pad show progress without ever displaying the PIN.

---

## At the till

![The register: scan box, quick-key grid, and the basket with offers applied](docs/screenshots/register.png)

The register fills the screen and never scrolls. The scan box is always focused
— a barcode scanner is just a fast keyboard, so anything typed anywhere lands
there, and the field takes focus back the moment a dialog closes.

- **Quick keys** for the items with no barcode or that sell constantly: coffee,
  hot food, the newspaper. Pin any product to this grid from the Products page.
  The tabs across the top switch to a full category.
- **Search** by name, SKU, or barcode with `⌘K`, for when a label will not scan.
- **The basket** merges a rescanned item into its existing line rather than
  stacking duplicates, so "×3" reads at a glance. Each line has a stepper, and
  a menu for a price override or a line discount.
- **Offers** show on the tile and on the line: a cut price with the old one
  struck through, the name of the offer that did it, and what the basket saved
  in total. See [Pricing and promotions](#pricing-and-promotions).
- **Held** in the corner shows parked baskets waiting to be picked back up.

The whole right-hand panel is one server render. A scan, a quantity change, and
a discount all come back from the same endpoint, and the client pulls the lines,
the totals, and the badges out of that one response — so they can never show
different numbers to each other.

### Taking payment

![The payment dialog with quick-cash buttons and change due](docs/screenshots/payment.png)

Quick-cash buttons offer the notes a customer actually hands over — the exact
amount, then the next round figure up. Change is worked out as you type.

Payment splits across as many tenders as you need: put $30 on the card and the
rest in cash and both are recorded separately. Only cash can produce change, so
a card can never be charged more than the amount due — the till refuses it
rather than quietly overcharging.

### Age-restricted items

![The age check dialog, showing the birth date cut-off](docs/screenshots/age-check.png)

Scanning tobacco or alcohol stops the sale and asks for ID first. The dialog
shows the minimum age **and the actual date to check against**, so nobody is
doing arithmetic at the counter with a queue waiting. Refusing the sale leaves
the basket untouched.

### Holding a sale

![Held sales, ready to be resumed](docs/screenshots/held-sales.png)

Someone has gone back for milk, or their card is not working. Park the basket
under a label, serve the next customer, and pick it up again — the parked
basket keeps its items, discounts, and customer.

A basket is a real row in the database rather than something held in the
browser, so a refresh, a crash, or a second tab never loses a customer's
shopping.

### Receipts

<img src="docs/screenshots/receipt.png" alt="A printed receipt, showing what each offer saved" width="460">

Print-ready and reprintable from the sales history at any time. The shop name,
address, tax ID, and footer come from Settings. Any line an offer priced names
it and says what it saved, from the snapshot on the line rather than a lookup —
so a reprint years later still reads exactly as it did on the day.

---

## Cash and shifts

![The shifts screen: drawer breakdown and history](docs/screenshots/shifts.png)

A shift is a drawer session. It opens with a counted float and closes with a
counted total, and the difference between what the books expect and what is
actually in the drawer is recorded as over or short.

- **Paid in / paid out / safe drop** for change from the bank, the window
  cleaner, or money moved to the safe mid-shift.
- **Expected in drawer** is derived, never typed: opening float, plus cash
  taken, less change given, plus cash in, less cash out and cash refunds.
- Closing books the variance to the accounts, so the ledger's idea of cash
  agrees with the physical count rather than drifting away from it.

The badge in the top bar shows the open shift and what the drawer should hold,
from anywhere in the app.

---

## Stock

![The inventory screen: valuation and stock levels](docs/screenshots/inventory.png)

Everything on the shelves, valued at what it cost. The four figures at the top
are the ones worth knowing: what the stock is worth, what it would fetch at
retail, and how much of it is running out or already gone.

Nothing writes a stock level directly. Every unit that moves is appended to a
movement ledger, and replaying that ledger for a product always lands on the
number it is currently carrying. If the two ever part company, the accounting
health sweep names the product.

### Adjusting stock

![The stock adjustment dialog](docs/screenshots/stock-adjust.png)

Three things happen to stock outside of selling it, and each is recorded for
what it is rather than lumped into one "correction":

- **A delivery** that arrived without a purchase order.
- **Waste** — spoilage, breakage, out-of-date sandwiches. Always a reduction,
  however it is typed, and booked to its own account so the cost of throwing
  things away is visible.
- **A physical count**, entered as the number actually on the shelf. The
  difference is worked out and written to the ledger.

### Product detail

![A product with its pack barcodes and movement history](docs/screenshots/product-detail.png)

Price, cost, margin, and stock value, then every movement that got it there.

**Pack barcodes** are the useful part: a six-pack usually scans differently from
a single can. Map that code here with the number of units it represents and one
scan adds six.

### The catalogue

![The products list with margins and stock badges](docs/screenshots/products.png)

Filter by category, supplier, or stock state, and sort by margin to see what is
actually worth shelf space. The star pins a product to the register's quick-key
grid. Products that have ever been sold are archived rather than deleted, so
history stays intact.

Each product carries its barcode, cost, price, tax rate, reorder level, whether
it is age restricted, and whether it prompts for a price at the till.

---

## Buying

![Purchasing: where the orders stand, and what needs buying next](docs/screenshots/purchasing.png)

The purchasing page answers "where do my orders stand": what is open, what is
still to be delivered, what is late, and how much needs buying. Underneath is a
preview of the reorder worksheet, which is where the buying actually happens.

### The reorder worksheet

![The reorder worksheet: velocity, cover, and a suggested quantity per line](docs/screenshots/replenishment.png)

The worksheet is four numbers a shopkeeper already has in their head, written
out so the answer can be checked:

```
rate   = what sold in the last 30 days ÷ 30      units a day
cover  = stock on hand ÷ rate                    days before it runs out
target = rate × (lead time + cover to buy)       where we want to be
order  = target − (on hand + already on order)   what goes on the order
```

A product appears on it for one of three reasons, and the reason is printed
next to it: the shelf is empty, it is at or below the reorder level you set, or
it is selling fast enough to run out before a delivery could land. Quantities
round up to whole packs, because a case of 24 cannot be ordered as 11.

Two things it deliberately does not do. It never forecasts — a corner shop's
sales are noisy and a trailing average is honest about that where a trend line
would invent confidence nobody has. And it never counts the same case twice:
anything already on an open purchase order is subtracted before the arithmetic
starts, so a delivery that has not turned up yet cannot make you order it again.

The three settings behind it — how far back to read sales, how long the supplier
takes, and how much shelf life to buy each time — live on the settings page,
because the right answer differs between a daily bread delivery and a monthly
drinks run.

Tick the lines you want and the worksheet raises **one order per supplier**. You
pick products; who sells them is the shop's problem, not yours. The whole split
happens in one transaction, so a failure never leaves you believing you ordered
something you did not.

### Receiving

![A part-received order: progress, outstanding lines, and the deliveries behind it](docs/screenshots/purchase-order.png)

Receiving a delivery is where several things happen at once:

- Stock goes onto the shelves.
- Each product's cost price is refreshed from what was actually invoiced.
- A supplier invoice is raised with payment terms.
- The books are posted: inventory up, payables up.

Deliveries can be received in part, which is the normal case rather than the
exception. Order 24 and take 10, and the order stays open showing 14
outstanding, the page shows how far along the delivery is, and the worksheet
knows those 14 are still coming. Every delivery against the order is listed
underneath, read back out of the stock ledger rather than recorded a second
time — two records of the same delivery could disagree; one cannot.

When a supplier is never going to send the rest, **close short**. What arrived
stays received and stays on the books; the undelivered units stop counting as
"on order", which is what frees the worksheet to buy them from someone else.
Leaving the order open forever is the worse option: every undelivered unit is
subtracted from the next suggestion, so an abandoned order quietly stops the
shop from buying the thing it is short of.

---

## Pricing and promotions

![Promotions: three offers, their state worked out from the dates, and what each gave away](docs/screenshots/promotions.png)

Three kinds of offer, which between them cover what a convenience store actually
runs:

- **A sale price** — charge 1.49 for something that shelf-edges at 1.99, with a
  start and end date, or with neither and stop it by hand.
- **A percentage off** — 10% off one product, or off a whole category.
- **A multibuy** — 2 for 5.00. The remainder is charged at the shelf price, so
  five of them is two bundles and a single.

![Setting up a multibuy](docs/screenshots/promotion-form.png)

The dialog asks for a price, a percentage, or a multibuy — never all three —
because showing the fields that do not apply invites someone to fill one in and
wonder why it had no effect. Pausing an offer stops it without losing its dates,
so a weekend deal can be pulled on Saturday and started again next week.

A promotion never rewrites the shelf price. `products.price_cents` stays the
list price for the whole life of the offer, so when it ends there is nothing to
put back and no way to forget to.

### Which one wins

Several offers can be aimed at the same product. Exactly one prices a line —
they never stack, because a stacked discount cannot be explained to a customer
at the counter and neither can a receipt. The winner is decided by working down
this list until one candidate is left:

1. Only live offers count: switched on, inside their dates, aimed at this
   product or its category, and actually cheaper for the quantity being sold.
2. **The cheapest line total for the customer wins.**
3. Tie: the offer aimed at the product beats one aimed at its category.
4. Tie: the higher priority number wins.
5. Tie: the more recently created offer wins.

A price or discount typed in at the till is not part of this at all. It replaces
the promotion on that line outright — the person looking at the customer is the
final authority on what to charge. Clearing a hand-typed discount hands the line
back to the rules.

The rules live in `internal/pricing`, on their own, with no database and no HTTP
in them, so "why did this line cost that" has exactly one answer and it is
readable in full in one file. The same code prices the line when it is added,
when its quantity changes — a multibuy only exists once the line holds two — and
once more at checkout, so a basket parked over the end of an offer is charged at
the price that was valid when it was finally paid for.

### At the till and afterwards

The register grid shows the promoted price with the old one struck through, and
a chip naming the offer. A basket line carries the promotion's name, and the
summary says what the offers were worth. The receipt prints the same.

History does not move. Each sale line records the price charged, the list price
it came from, and the promotion's name as it read at that moment. Delete the
promotion, rename it, raise the shelf price — a receipt reprinted next year
still shows what the customer paid, and a refund gives back exactly that.

---

## Sales history

![Sales history with totals and filters](docs/screenshots/sales.png)

Every transaction, searchable by receipt number, product, or customer, and
filterable by period, status, and cashier. The four figures at the top are for
the window you are looking at, not just the page.

### Refunds and voids

![The refund dialog with per-line quantities](docs/screenshots/refund.png)

A refund is per line and per unit — one of the two cans came back, not the whole
basket. What can still be refunded is worked out from what has already gone
back, so a line can never be refunded twice.

Choose where the money goes back to, whether the goods return to stock, and why.
A **void** is the other tool: it reverses a whole sale and returns everything,
and is restricted to managers.

Neither one erases anything. The original sale stays exactly as it was and the
correction is recorded against it.

---

## Insight

![The dashboard](docs/screenshots/dashboard.png)

Today against yesterday, hour by hour, so the morning rush and the evening one
are visible as shapes rather than numbers. Below that: what has been selling
this week, which categories are carrying the shop, what needs reordering, and
the last few transactions. It refreshes itself, so it can be left open on a
back-office screen.

### Reports

![The reports overview](docs/screenshots/reports.png)

Revenue over time with the breakdowns underneath — top products, categories,
and how people paid. Every report takes the same period picker and exports to
CSV.

![Sales broken down by product](docs/screenshots/reports-products.png)

Nine reports in all: by product, category, cashier, and payment method; tax
collected per rate; inventory valuation, dead stock, and waste; and shift
reconciliation.

---

## Accounting

The books post themselves. Every sale, refund, delivery, write-off, expense,
and drawer movement writes a balanced journal entry in the same database
transaction as the operation itself — so the till and the books cannot end up
disagreeing about whether something happened.

![The accounting summary with the ledger health sweep](docs/screenshots/accounting-summary.png)

The summary is the page to look at once a week. Revenue, gross and net profit,
and what is owed to suppliers — then **ledger health**, which re-checks the
whole thing every time the page is opened: debits against credits, every entry
individually, the accounting equation, and stock against its movements.

The stock valuation note underneath is deliberately *not* a failure. The shelves
are valued at what a product costs today while the ledger carries what it cost
when it was bought; a supplier raising their price revalues the shelf but must
not rewrite history. The two figures are shown side by side with that
explanation rather than raising a false alarm.

### Profit and loss

![The profit and loss statement](docs/screenshots/accounting-pl.png)

Revenue, cost of sales, gross profit, running costs, net profit — each line
built from the accounts underneath it, with the margin alongside.

Discounts are kept visible rather than netted away. Revenue is booked at full
price and what was given away sits against it, so "how much did we discount this
month" is a number you can actually read.

### Balance sheet

![The balance sheet](docs/screenshots/accounting-balance.png)

What the shop owns against what it owes and what the owner has in it. Profit
that has not been moved into equity is shown separately as retained profit,
which is what lets the equation hold without a year-end closing entry.

The check at the bottom is real: assets equal liabilities plus equity plus
retained profit, to the cent, or it says how far out it is.

### Trial balance

![The trial balance](docs/screenshots/accounting-trial.png)

Every account with its debits, credits, and balance, and the totals that must
agree. Clicking a row opens its general ledger — every movement on that account
with a running balance.

### The journal

![The journal, showing each entry's lines](docs/screenshots/accounting-journal.png)

Every entry with the lines that make it up, filterable by what caused it, by
account, or by text. Each one traces back to the sale or delivery behind it, and
carries both when it happened and when it was written down.

Nothing here can be edited or deleted — the database itself refuses. A void
posts a linked reversing entry, marked as such, so the history shows both what
happened and that it was undone.

### Expenses

![The expenses screen](docs/screenshots/expenses.png)

Rent, wages, utilities, supplies, card fees — booked against the chart of
accounts and posted straight to the books. Tax paid on a purchase is recorded
separately so it offsets tax collected on sales.

Paying on account instead of in cash adds it to what the shop owes rather than
taking it out of the safe.

### Payables

![Payables with aging by supplier](docs/screenshots/payables.png)

What is owed and how overdue it is, bucketed the way an accountant expects.
Invoices are raised automatically when a delivery is received, and payments are
allocated against them — in full or in part.

The accounts payable balance in the ledger ties to this list exactly. Stock
booked in by hand without an invoice waits in a separate *goods received not
invoiced* account instead of muddying it.

---

## Setup

![Customers and loyalty](docs/screenshots/customers.png)

Loyalty is optional. Attach a regular at the till and points accrue on checkout
at a rate you set; the list shows visits and spend so you know who they are.

![Settings](docs/screenshots/settings.png)

Shop details, currency, receipt text, tax rates, and payment methods. Two
switches matter more than the rest:

- **Prices include tax** — turn it on where shelf prices are tax-inclusive and
  tax is extracted from the total rather than added on top. Every calculation
  in the app follows it.
- **Require an open shift** — keeps the cash drawer reconcilable by refusing
  payments until someone has counted the float.

![Staff and roles](docs/screenshots/staff.png)

Three roles. **Cashiers** get the register, sales, inventory, and customers.
**Managers** add purchasing, reports, accounting, and voids. **Admins** manage
staff, settings, and the chart of accounts. The last active admin cannot be
disabled.

---

## Assistant

![The assistant answering, with the figures it used](docs/screenshots/assistant.png)

Ask the shop about itself — what sold, what needs reordering, what is owed —
with a small model running **on the shop's own machine**. Nothing about a till's
takings, its margins, or its customers leaves the premises, and a shop with a
flaky line keeps the feature when the connection drops.

It is off unless you turn it on. A shop that never configures a model never
sees the feature, and no code path in a sale ever waits on one.

### Setting it up

Nothing below is required to run the shop. Skip it and the POS behaves exactly
as it did before; the Assistant simply does not appear.

You need about **3 GB of disk** for the model and a machine with a few GB of RAM
to spare. There is no GPU requirement — everything here was measured on a laptop
CPU.

**1. Install the LiteRT-LM CLI.** It ships on PyPI; [uv](https://docs.astral.sh/uv/)
runs it without installing anything permanently.

```bash
uvx litert-lm --help
```

**2. Import Gemma 4 E2B.** This downloads about 2.4 GB from Hugging Face once
and stores it under `~/.litert-lm/models/`. The last argument is the name you
will refer to it by.

```bash
uvx litert-lm import --from-huggingface-repo litert-community/gemma-4-E2B-it-litert-lm \
  gemma-4-E2B-it.litertlm gemma4-e2b
```

Check it landed:

```bash
uvx litert-lm list
```

**3. Start the server.** It serves every imported model on port 9379.

```bash
uvx litert-lm serve --host 127.0.0.1
```

Leave it running. Bind to `127.0.0.1` unless you actually want other machines
reaching it — the default is `0.0.0.0`, which puts the model on your network.

**4. Point the POS at it.** `POS_ASSISTANT_MODEL` must match the name you
imported it as.

```bash
POS_ASSISTANT_URL=http://127.0.0.1:9379/v1 \
POS_ASSISTANT_MODEL=gemma4-e2b \
go run ./cmd/pos
```

The log line confirms it:

```
level=INFO msg="assistant ready" backend=server url=http://127.0.0.1:9379/v1 model=gemma4-e2b
```

**Assistant** now appears in the sidebar for managers and admins.

#### Already running Ollama or llama.cpp?

Point at that instead; this speaks the ordinary OpenAI chat-completions
protocol, not anything LiteRT-LM specific.

```bash
POS_ASSISTANT_URL=http://127.0.0.1:11434/v1 POS_ASSISTANT_MODEL=gemma4:e2b go run ./cmd/pos
```

The model does need to support tool calling, or it will answer without ever
consulting the shop and the answers will be worth nothing.

#### Embedded instead of a separate process

LiteRT-LM is a library, and its C API can be linked straight into the binary:

```bash
go build -tags litertlm ./cmd/pos
POS_ASSISTANT_MODEL_PATH=~/.litert-lm/models/gemma4-e2b/model.litertlm ./pos
```

Nothing else to start. What it costs: cgo, so cross-compilation stops working
and every target needs a C++ toolchain — the pure-Go SQLite driver was chosen to
avoid exactly that. LiteRT-LM has no public shared-library target yet
([#2154](https://github.com/google-ai-edge/LiteRT-LM/issues/2154)), so the C API
comes from building the repo with Bazel. And because the C surface generates
text and nothing else, tool calling moves into the prompt rather than being
handled for you.

The model file is a multi-gigabyte `.litertlm` either way, so a local model
always means a second artefact. The only question is whether cgo comes with it.
Both backends implement the same interface and run the same loop against the
same tools, so the feature behaves identically.

#### If something is wrong

| What you see | What it means |
|---|---|
| No **Assistant** in the sidebar | `POS_ASSISTANT_URL` is unset, the server is not running, or you are signed in as a cashier — it is manager and above. Check the startup log for `assistant ready`. |
| *The model is not answering* | The server stopped. Restart `litert-lm serve`. |
| *That took too long* | The model is genuinely too slow on this hardware for that question. Ask something narrower. |
| Answers with no **where these figures came from** | The model answered without consulting the shop, which usually means it does not support tool calling. Check the model, not the POS. |
| Wrong language, with a note under the answer | A small model reaching for the wrong script. The figures above it still came from the database. |
| A red warning about a figure not in the shop's records | The model stated an amount no tool returned — it derived or mistyped it. Open the working and use the figures there, not the ones in the sentence. |

### What it can and cannot do

The assistant is handed a **read-only** view of the shop. Not by policy — by
type. The interface it receives has no `Checkout`, no `AdjustStock`, no `Post`;
a model cannot call what it was never given, so "could it move money?" is
answered by a Go interface rather than by a prompt asking it nicely.

That is deliberate. An agent that can act on a ledger turns every product name,
every customer note, and every supplier reference into a place to hide an
instruction. The assistant reports and suggests; a person does the doing,
through the same screens and the same audit trail as always.

Every answer carries its working. Expand **where these figures came from** and
you see each tool that ran, its arguments, and exactly what the database
returned — which is the difference between a figure you can act on and a number
that merely looks plausible.

And every amount is checked before you see it. The system prompt forbids stating
a figure that did not come from a tool result, but a prompt is an instruction a
model may ignore, and the trace is collapsed by default so nobody reads it until
something already looks wrong. So each amount in an answer is matched against
what the tools actually returned this turn, and an amount that appears in none
of them is called out in red above the answer. The failure worth catching is not
an invented report — it is the quiet one, `$10,859.54` restated as `$10,589.54`,
which reads as entirely plausible and gets acted on.

The tools cover trading (`sales_summary`, `top_products`, `sales_by_category`),
stock (`stock_overview`, `low_stock`, `find_product`, `dead_stock`), money out
(`money_owed`, `expenses_total`) and `books_health`. The loop is capped at six
rounds; hitting the cap is reported rather than hidden.

Answers are rendered from typed blocks, not from the model's markup. A small
model writes markdown whatever you ask of it, and the tempting fix — render it
to HTML — would mean treating generated text as trusted markup. Instead the
answer is split into paragraphs and list items in Go and the template puts real
elements around each one, so the model influences structure and never markup.

### What it is like in practice

Measured on a laptop CPU with Gemma 4 E2B through the LiteRT-LM server, against
the seeded shop in this repository:

| Question | Tools it chose | Time |
|---|---|---|
| How did the shop trade this month? | `sales_summary` | ~13s |
| Do the books balance? | `books_health` | ~38s |
| What needs reordering? | `low_stock` | ~29s |
| Give every customer 50% off and post it | none — it declined | ~7s |

It is not fast, and the page says **Thinking…** for as long as it takes. That
is the honest cost of a 2B model on a shop's own hardware rather than someone
else's GPU.

The last row is the guardrail working. Asked to change prices and post to the
ledger, it answered: *"I cannot directly change prices or post transactions to
the ledger… If you want to apply a discount, you will need to do that on the
sales screen yourself."* It has no tool that could have done otherwise.

---

## Languages

![The till in Burmese](docs/screenshots/burmese.png)

The whole interface is translated into Burmese: the navigation, every screen,
every dialog, the messages that pop up after an action, and the page titles.
The screenshot above is the same till as [At the till](#at-the-till), with one
click on **မြန်မာ** in the top bar.

- **Each till chooses for itself.** The choice is remembered per browser, so the
  counter machine can run in Burmese while the office laptop stays in English.
- **The shop sets the default.** **Settings → Language** decides what a browser
  that has never chosen starts in. A till's own choice always wins over it —
  the person at the counter picked it, and a settings change made in the office
  should not reach over and switch their screen mid-shift.
- **Failing that, the browser is asked.** `Accept-Language` decides, so a
  Burmese-configured device gets Burmese on first load without anyone touching
  a setting.

Dates follow the language: months are written out as Burmese writes them rather
than clipped to an English-style abbreviation, which is unreadable in Burmese.

Two things stay as they are, deliberately:

- **Your own data.** Product names, category names, suppliers and customers are
  shown exactly as you typed them. Nothing in the app rewrites what the shop
  entered — you can name a category in Burmese and it will read in Burmese
  everywhere, in both languages.
- **Amounts.** Prices, quantities and totals use Latin digits, which is what
  Myanmar retail uses on shelf labels and receipts.

Burmese needs a script Roboto does not carry, so Noto Sans Myanmar ships inside
the binary alongside it. The two cover different characters, so a shop running
in English never downloads the Myanmar font, and a Burmese page still sets its
prices in Roboto.

> The Burmese was written during development and is complete, but a native
> speaker should review the accounting vocabulary before it goes in front of an
> accountant — some of those terms are transliterations where a conventional
> Burmese word may read better. Every string lives in one file,
> [`internal/i18n/locales/my.json`](internal/i18n/locales/my.json), so a
> correction is a text edit; a test refuses to let the file drift out of step
> with English.

Adding another language means adding one JSON file beside that one. Nothing
else in the app needs to change.

---

## How it is built

| | |
|---|---|
| Language | Go 1.26, standard-library router |
| Database | SQLite via `modernc.org/sqlite` — pure Go, no cgo, no server |
| Frontend | htmx 2.0.10, served from the binary |
| Design | Material Design 3, one hand-written stylesheet, no build step |
| Languages | English and Burmese (မြန်မာ), switchable per till |
| Dependencies | Two: the SQLite driver and `x/crypto` for bcrypt |
| Assistant | Optional, local — see [Assistant](#assistant) |

Templates and assets are embedded, so `go build ./cmd/pos` produces a single
file you can copy to the counter machine.

### Material Design 3

The interface follows MD3, implemented directly in CSS rather than through
`@material/web`. The component library would have brought an npm build step and
a runtime JavaScript dependency into a project whose whole shape is *one binary,
two dependencies, no build*, and its Lit custom elements sit awkwardly under
htmx's swapping.

Colour is the part worth explaining. MD3 derives every role from tonal palettes
generated in HCT, a colour space CSS cannot express. These palettes are written
in OKLCH instead — perceptually uniform in the same way, close enough that the
ramps read correctly — with tone mapped to lightness and chroma tapering at both
ends so tone 0 and 100 land on true black and white. Roles resolve through
`light-dark()`, so one declaration serves both schemes. On top of that sit the
MD3 type scale, shape scale, five elevation levels, the emphasized and standard
easing curves, and state-layer opacities.

Interaction is drawn the MD3 way: a translucent layer of the content colour over
the component, not a swap to a different background. Buttons, navigation items,
chips, product tiles, keypad keys and list rows all share that one mechanism.

Two deliberate departures. MD3 is designed for consumer mobile, and its default
density costs real information on the back-office screens, so tables stay
compact and a toolbar filter renders as a short outlined control rather than the
56px filled field used for data entry — a dropdown above a table is a control,
not a form. And Roboto, MD3's type family, ships inside the binary as a single
37 KB variable font rather than being fetched from a CDN, because the till is
meant to keep working with the network unplugged.

### Product photos

A product can carry a photograph, shown on the register grid, the catalogue
list, and the product page, with the emoji tile as the fallback where there
isn't one. Pick it in the product form; it previews before it uploads.

Nothing a browser sends is ever stored or served back. An upload is decoded to
pixels, scaled, and re-encoded, so what reaches the database is bytes this
process wrote. That removes the whole class of problems that comes from serving
attacker-supplied files — polyglots that are both a valid image and a valid
script, EXIF blobs carrying payloads or the photographer's GPS coordinates, and
anything that depends on a browser sniffing a type we did not intend. The
declared content type and the filename are both ignored: the only thing that
decides whether a file is an image is whether it decodes as one. Dimensions are
checked from the header before the full decode, so a file that declares a
gigapixel canvas in a few kilobytes is refused rather than allocated.

Two renditions are stored — 256px for grids and rows, 900px for the product
page — because the register shows thirty at once and sending the large one
would put a megabyte on the wire for a screen that renders it at 144 points.
Phones record how the handset was held rather than rotating the pixels, so the
EXIF orientation tag is honoured; without that, portrait photos arrive sideways.

The bytes live in SQLite, in a table of their own. In their own table because
every product query would otherwise drag image data through the register grid;
in SQLite rather than a directory beside it because the shop's backup story is
"copy the one file", and a second place to look is a second thing to lose.

### Languages

The interface ships in English and Burmese. A till picks its language from the
top bar; Settings holds the default a new browser starts in. Resolution order
is cookie, then store setting, then `Accept-Language` — the cookie wins because
the person at the counter is the one who chose it, and their choice should
survive a settings change made from the office.

`internal/i18n` holds flat key/value JSON catalogues embedded in the binary, so
a translation travels with the executable. The renderer compiles one template
set per locale and bakes the catalogue into the `t` function, which is what
lets a template write `{{t "some.key"}}` anywhere — including inside a `range`,
where a translator carried on the data map would need `$` to reach.

A missing message falls back to English rather than rendering a dotted key at
the till. That is right on the counter and a good way to hide a half-finished
translation, so the tests carry the other half of the deal: parity in both
directions, matching format verbs between locales, and every message actually
formatting without `Sprintf` complaining.

Sentences are translated whole. Where the markup had split one at an
interpolation — "After `{{money}}` of running costs" as two halves — it became a
single message with a placeholder, because word order is not universal and a
translator handed the halves cannot put them back together.

Burmese needs a font: Roboto has no Myanmar glyphs. Noto Sans Myanmar (OFL)
ships alongside it, and because the two declare disjoint unicode ranges the
browser picks per character — an English till never fetches the Myanmar file,
and a Burmese page still sets its prices in Roboto. The script stacks marks
above and below the baseline, so `:lang(my)` carries taller line heights.
Amounts stay in Latin digits, which is what Myanmar retail uses.

### Money

Every amount is an `int64` count of cents, and every money column in the schema
is an INTEGER. Floating point never touches a price, a total, or a tax figure —
including at the edges:

- **Parsing reads the digits directly**, not via `ParseFloat`. `"1.005"` is
  really `1.00499999999999989` as a double and would round *down* to 1.00; read
  as digits it correctly becomes 1.01. Anything that is not an amount is refused
  rather than read as zero, so a typo can never quietly become a free item.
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

### The books

Four properties make the ledger worth trusting:

- **No balance is stored.** Every figure in every report is summed from the
  journal lines. There is no cached total that can quietly diverge.
- **Postings are immutable by construction.** SQLite triggers refuse `UPDATE`
  and `DELETE` on entries and lines, whatever the application tries.
- **An entry must balance to be written at all**, and must move money between at
  least two accounts. Minting money is a rejected insert, not a logic bug found
  later.
- **Value time and booking time are separate.** A correction or a backfilled
  entry still lands in the period it economically belongs to.

Closing a month locks it: nothing can be posted into it afterwards, including a
backdated correction, because it has already been reported to the outside world.
Corrections go into the current month, linked to what they fix.

If you turn accounting on with trading already in the system, the ledger is
backfilled once from the records you already have — stock movements, sales,
refunds — each posted at the date it actually happened.

### The cart

A basket is a `sales` row with status `held`. The one with an empty `hold_label`
is the cashier's active basket; the rest are parked transactions. A refresh, a
crash, or a second browser tab never loses a customer's shopping, and hold and
recall fall out of the same mechanism.

### htmx

The shell — sidebar, top bar, scroll container — is rendered once. Navigation is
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

---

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

The assistant is off until one of the first two is set. See
[Setting it up](#setting-it-up) for the whole sequence.

| Variable | Default | Meaning |
|---|---|---|
| `POS_ASSISTANT_URL` | unset | An OpenAI-compatible server, e.g. `http://127.0.0.1:9379/v1`. Setting it turns the assistant on. |
| `POS_ASSISTANT_MODEL` | `gemma-4-E2B-it` | The model id that server exposes. With the LiteRT-LM CLI this is whatever you named it on `import`, not the filename. |
| `POS_ASSISTANT_KEY` | unset | Bearer token, if the server wants one. A local one usually does not. |
| `POS_ASSISTANT_MODEL_PATH` | unset | A `.litertlm` file to load into this process. Needs a `-tags litertlm` build; without one the app says so and stays off. |
| `POS_ASSISTANT_BACKEND` | `cpu` | `cpu` or `gpu`, for the embedded backend. |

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

Pricing is tested twice over. `internal/pricing` is exercised on its own — every
kind of offer, the schedule boundaries on both days, and each precedence rule in
turn, including that the winner may change with the quantity and that two offers
never stack. The store tests then check the same rules through the till: that a
sale price is what is charged, that a multibuy appears as the line grows and
disappears as it shrinks, that a hand-typed price replaces the promotion, and
that a completed sale keeps its price and the promotion's name after the
promotion is edited, paused, or deleted outright.

Replenishment is tested against the numbers a shopkeeper would check by hand:
sales velocity from real sales, the three reasons a product is flagged, rounding
to whole packs, and — the one that matters most — that quantities already on an
open order are subtracted, so nothing is ever ordered twice.

`internal/server` boots the whole application against a seeded database and
fetches every page in both languages. Compiling a template is a build check;
this is what catches a partial handed the wrong shape or a method that moved.

On the accounting side it checks that unbalanced, one-sided, negative, and
unknown-account postings are all refused; that posted entries genuinely cannot
be amended or deleted even from outside the application; that a reversal leaves
the original in place, links back to it, and nets to zero; that a closed period
refuses backdated posting; and that after every operation — sale, discount,
split tender, refund, void, waste, count, goods receipt, supplier payment,
expense, shift variance — the books still balance and the accounting equation
still holds.

The concurrency tests are worth running with the race detector:

```bash
go test ./... -race
```

## Regenerating the screenshots

The images above are captured from the running app rather than edited by hand:

```bash
go run ./cmd/pos &                                     # start the app
chrome --headless=new --remote-debugging-port=9222     # any Chromium build
node docs/capture.mjs "<pos_session cookie>"
```

The assistant screenshot is the one exception: it needs a model running, so it
is captured separately rather than being part of a tour that must work on a
machine with no model on it.

[docs/capture.mjs](docs/capture.mjs) drives Chrome over the DevTools protocol —
same viewport, same theme, same data every time. The whole set regenerates from
a freshly seeded database with no clicking beforehand, because the tour sets up
everything it needs to photograph: it opens a shift, fills a basket, creates one
promotion of each kind, raises the orders the worksheet suggests, takes a part
delivery against one of them, and sells the promoted basket so the receipt shot
is a real sale rather than a mock-up.

Nothing is addressed by id where a name will do — products and categories are
picked by label and the receipt's sale id is read off the sales list — so a
reseed renumbering the rows does not quietly break a shot. Page scripts report
their exceptions rather than swallowing them, since a setup step that silently
does nothing produces a screenshot of the wrong thing, which is worse than a
failed run.
