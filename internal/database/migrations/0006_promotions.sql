-- Scheduled prices and promotions, and the sale-line columns that remember
-- which one priced a sale.
--
-- Design rules, in the order they matter:
--
--   1. A promotion never rewrites a product's shelf price. products.price_cents
--      stays the list price for the whole life of the offer, so when the offer
--      ends there is nothing to put back and no way to forget to.
--   2. A sale line records the price charged, the list price it came from, and
--      the promotion's name as it read at that moment. A receipt reprinted in
--      December must show what the customer paid in June, whatever has happened
--      to the promotion since.
--   3. promotion_id is deliberately a plain integer, not a foreign key. It says
--      "this line was priced by promotion 7" for reporting, but a March receipt
--      must not depend on a row somebody tidies up in April.
--   4. One promotion prices a line. They never stack — see internal/pricing for
--      the precedence rules, which are stated once and only there.

CREATE TABLE promotions (
    id                 INTEGER PRIMARY KEY AUTOINCREMENT,
    name               TEXT    NOT NULL,
    -- sale_price  -> charge price_cents per unit instead of the shelf price
    -- percent_off -> take percent_bp off the line
    -- bundle      -> bundle_qty of them for bundle_price_cents
    kind               TEXT    NOT NULL CHECK (kind IN ('sale_price', 'percent_off', 'bundle')),
    scope              TEXT    NOT NULL CHECK (scope IN ('product', 'category')),
    product_id         INTEGER REFERENCES products (id) ON DELETE CASCADE,
    category_id        INTEGER REFERENCES categories (id) ON DELETE CASCADE,
    price_cents        INTEGER NOT NULL DEFAULT 0,
    percent_bp         INTEGER NOT NULL DEFAULT 0,
    bundle_qty         REAL    NOT NULL DEFAULT 0,
    bundle_price_cents INTEGER NOT NULL DEFAULT 0,
    -- Local calendar dates, both inclusive. NULL means "no bound": a promotion
    -- with neither runs until someone switches it off.
    starts_on          TEXT,
    ends_on            TEXT,
    -- Breaks a tie when two offers save the customer exactly the same amount.
    priority           INTEGER NOT NULL DEFAULT 0,
    is_active          INTEGER NOT NULL DEFAULT 1,
    notes              TEXT    NOT NULL DEFAULT '',
    created_at         TEXT    NOT NULL,
    updated_at         TEXT    NOT NULL,
    -- A promotion points at exactly one thing, so "which product does this
    -- apply to" is never an ambiguous question.
    CHECK ((scope = 'product'  AND product_id  IS NOT NULL AND category_id IS NULL)
        OR (scope = 'category' AND category_id IS NOT NULL AND product_id  IS NULL))
) STRICT;

CREATE INDEX idx_promotions_product ON promotions (product_id) WHERE product_id IS NOT NULL;
CREATE INDEX idx_promotions_category ON promotions (category_id) WHERE category_id IS NOT NULL;
CREATE INDEX idx_promotions_live ON promotions (is_active, starts_on, ends_on);

-- What the line was priced at before any promotion touched it.
ALTER TABLE sale_items ADD COLUMN list_price_cents INTEGER NOT NULL DEFAULT 0;
-- Which promotion did it, and what it was called at the time. The label is the
-- one the receipt prints; it is a snapshot, never a lookup.
ALTER TABLE sale_items ADD COLUMN promotion_id INTEGER NOT NULL DEFAULT 0;
ALTER TABLE sale_items ADD COLUMN promotion_label TEXT NOT NULL DEFAULT '';
-- 'auto'   -> the line is priced by the rules and is re-priced when it changes
-- 'manual' -> a person set this price or discount, and the rules leave it alone
ALTER TABLE sale_items ADD COLUMN pricing_mode TEXT NOT NULL DEFAULT 'auto';

-- Everything sold before promotions existed was sold at its list price.
UPDATE sale_items SET list_price_cents = unit_price_cents;

-- The whole-basket discount, kept apart from the total.
--
-- sales.discount_cents is a derived figure: line discounts plus the basket one.
-- It used to be both the input and the output of the totals calculation, which
-- meant a line discount was read back as a basket discount the next time
-- anything on the sale changed, and taken off a second time. Promotions write
-- line discounts on ordinary baskets, so what was a latent bug would have
-- become an everyday one. Input and output now live in separate columns.
ALTER TABLE sales ADD COLUMN basket_discount_cents INTEGER NOT NULL DEFAULT 0;

-- Recover the basket part of existing sales exactly: whatever the stored total
-- discount is over and above the sum of the line discounts.
UPDATE sales SET basket_discount_cents = MAX(
    0,
    discount_cents - (SELECT COALESCE(SUM(discount_cents), 0)
                      FROM sale_items WHERE sale_items.sale_id = sales.id)
);

-- How the reorder worksheet reads sales history and how far ahead it buys.
-- Days, all three, because that is how a shopkeeper thinks about deliveries.
INSERT INTO settings (key, value) VALUES
    ('replenish_window_days', '30'),
    ('replenish_lead_days',   '3'),
    ('replenish_cover_days',  '14')
ON CONFLICT (key) DO NOTHING;
