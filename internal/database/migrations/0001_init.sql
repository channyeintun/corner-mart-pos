-- Core schema for a single-store convenience POS.
--
-- Conventions:
--   * money  -> INTEGER, minor units (cents). Never REAL.
--   * qty    -> REAL, so weighed goods (0.35 kg) work alongside unit counts.
--   * rates  -> INTEGER basis points (700 = 7.00%).
--   * time   -> TEXT, RFC3339 UTC, written by the application.

CREATE TABLE settings (
    key   TEXT PRIMARY KEY,
    value TEXT NOT NULL
) STRICT;

CREATE TABLE users (
    id            INTEGER PRIMARY KEY AUTOINCREMENT,
    name          TEXT    NOT NULL,
    username      TEXT    NOT NULL UNIQUE,
    pin_hash      TEXT    NOT NULL DEFAULT '',
    password_hash TEXT    NOT NULL DEFAULT '',
    role          TEXT    NOT NULL CHECK (role IN ('admin', 'manager', 'cashier')),
    color         TEXT    NOT NULL DEFAULT '',
    is_active     INTEGER NOT NULL DEFAULT 1,
    created_at    TEXT    NOT NULL,
    updated_at    TEXT    NOT NULL
) STRICT;

CREATE TABLE sessions (
    token      TEXT PRIMARY KEY,
    user_id    INTEGER NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    created_at TEXT    NOT NULL,
    expires_at TEXT    NOT NULL
) STRICT;

CREATE INDEX idx_sessions_expires ON sessions (expires_at);

CREATE TABLE categories (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    name       TEXT    NOT NULL UNIQUE,
    color      TEXT    NOT NULL DEFAULT '#64748b',
    icon       TEXT    NOT NULL DEFAULT '',
    sort_order INTEGER NOT NULL DEFAULT 0,
    is_active  INTEGER NOT NULL DEFAULT 1
) STRICT;

CREATE TABLE suppliers (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    name       TEXT    NOT NULL UNIQUE,
    contact    TEXT    NOT NULL DEFAULT '',
    phone      TEXT    NOT NULL DEFAULT '',
    email      TEXT    NOT NULL DEFAULT '',
    address    TEXT    NOT NULL DEFAULT '',
    notes      TEXT    NOT NULL DEFAULT '',
    is_active  INTEGER NOT NULL DEFAULT 1,
    created_at TEXT    NOT NULL
) STRICT;

CREATE TABLE tax_rates (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    name       TEXT    NOT NULL UNIQUE,
    rate_bp    INTEGER NOT NULL DEFAULT 0,
    is_default INTEGER NOT NULL DEFAULT 0
) STRICT;

CREATE TABLE products (
    id                INTEGER PRIMARY KEY AUTOINCREMENT,
    sku               TEXT    NOT NULL UNIQUE,
    barcode           TEXT    NOT NULL DEFAULT '',
    name              TEXT    NOT NULL,
    category_id       INTEGER REFERENCES categories (id) ON DELETE SET NULL,
    supplier_id       INTEGER REFERENCES suppliers (id) ON DELETE SET NULL,
    tax_rate_id       INTEGER REFERENCES tax_rates (id) ON DELETE SET NULL,
    unit              TEXT    NOT NULL DEFAULT 'ea',
    cost_cents        INTEGER NOT NULL DEFAULT 0,
    price_cents       INTEGER NOT NULL DEFAULT 0,
    stock_qty         REAL    NOT NULL DEFAULT 0,
    reorder_level     REAL    NOT NULL DEFAULT 0,
    reorder_qty       REAL    NOT NULL DEFAULT 0,
    track_stock       INTEGER NOT NULL DEFAULT 1,
    is_open_price     INTEGER NOT NULL DEFAULT 0,
    is_age_restricted INTEGER NOT NULL DEFAULT 0,
    min_age           INTEGER NOT NULL DEFAULT 0,
    is_favorite       INTEGER NOT NULL DEFAULT 0,
    emoji             TEXT    NOT NULL DEFAULT '',
    is_active         INTEGER NOT NULL DEFAULT 1,
    created_at        TEXT    NOT NULL,
    updated_at        TEXT    NOT NULL
) STRICT;

CREATE INDEX idx_products_barcode ON products (barcode) WHERE barcode <> '';
CREATE INDEX idx_products_category ON products (category_id);
CREATE INDEX idx_products_active ON products (is_active, name);

-- Extra pack barcodes (a 6-pack scans differently from a single can).
CREATE TABLE product_barcodes (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    product_id INTEGER NOT NULL REFERENCES products (id) ON DELETE CASCADE,
    barcode    TEXT    NOT NULL UNIQUE,
    qty        REAL    NOT NULL DEFAULT 1,
    label      TEXT    NOT NULL DEFAULT ''
) STRICT;

CREATE TABLE customers (
    id            INTEGER PRIMARY KEY AUTOINCREMENT,
    name          TEXT    NOT NULL,
    phone         TEXT    NOT NULL DEFAULT '',
    email         TEXT    NOT NULL DEFAULT '',
    points        INTEGER NOT NULL DEFAULT 0,
    notes         TEXT    NOT NULL DEFAULT '',
    is_active     INTEGER NOT NULL DEFAULT 1,
    created_at    TEXT    NOT NULL
) STRICT;

CREATE INDEX idx_customers_phone ON customers (phone) WHERE phone <> '';

CREATE TABLE shifts (
    id                   INTEGER PRIMARY KEY AUTOINCREMENT,
    user_id              INTEGER NOT NULL REFERENCES users (id),
    opened_at            TEXT    NOT NULL,
    closed_at            TEXT,
    opening_float_cents  INTEGER NOT NULL DEFAULT 0,
    counted_cash_cents   INTEGER NOT NULL DEFAULT 0,
    expected_cash_cents  INTEGER NOT NULL DEFAULT 0,
    over_short_cents     INTEGER NOT NULL DEFAULT 0,
    status               TEXT    NOT NULL CHECK (status IN ('open', 'closed')),
    notes                TEXT    NOT NULL DEFAULT ''
) STRICT;

CREATE INDEX idx_shifts_status ON shifts (status, opened_at DESC);

CREATE TABLE cash_movements (
    id           INTEGER PRIMARY KEY AUTOINCREMENT,
    shift_id     INTEGER NOT NULL REFERENCES shifts (id) ON DELETE CASCADE,
    user_id      INTEGER NOT NULL REFERENCES users (id),
    kind         TEXT    NOT NULL CHECK (kind IN ('in', 'out', 'drop')),
    amount_cents INTEGER NOT NULL,
    reason       TEXT    NOT NULL DEFAULT '',
    created_at   TEXT    NOT NULL
) STRICT;

CREATE TABLE sales (
    id              INTEGER PRIMARY KEY AUTOINCREMENT,
    receipt_no      TEXT    NOT NULL UNIQUE,
    shift_id        INTEGER REFERENCES shifts (id),
    user_id         INTEGER NOT NULL REFERENCES users (id),
    customer_id     INTEGER REFERENCES customers (id) ON DELETE SET NULL,
    status          TEXT    NOT NULL CHECK (status IN ('held', 'completed', 'voided', 'refunded', 'partial_refund')),
    subtotal_cents  INTEGER NOT NULL DEFAULT 0,
    discount_cents  INTEGER NOT NULL DEFAULT 0,
    tax_cents       INTEGER NOT NULL DEFAULT 0,
    total_cents     INTEGER NOT NULL DEFAULT 0,
    cost_cents      INTEGER NOT NULL DEFAULT 0,
    paid_cents      INTEGER NOT NULL DEFAULT 0,
    change_cents    INTEGER NOT NULL DEFAULT 0,
    refunded_cents  INTEGER NOT NULL DEFAULT 0,
    note            TEXT    NOT NULL DEFAULT '',
    hold_label      TEXT    NOT NULL DEFAULT '',
    created_at      TEXT    NOT NULL,
    completed_at    TEXT,
    voided_at       TEXT,
    voided_by       INTEGER REFERENCES users (id),
    void_reason     TEXT    NOT NULL DEFAULT ''
) STRICT;

CREATE INDEX idx_sales_status_created ON sales (status, created_at DESC);
CREATE INDEX idx_sales_created ON sales (created_at DESC);
CREATE INDEX idx_sales_shift ON sales (shift_id);

CREATE TABLE sale_items (
    id               INTEGER PRIMARY KEY AUTOINCREMENT,
    sale_id          INTEGER NOT NULL REFERENCES sales (id) ON DELETE CASCADE,
    product_id       INTEGER REFERENCES products (id) ON DELETE SET NULL,
    name             TEXT    NOT NULL,
    sku              TEXT    NOT NULL DEFAULT '',
    qty              REAL    NOT NULL,
    refunded_qty     REAL    NOT NULL DEFAULT 0,
    unit_price_cents INTEGER NOT NULL,
    unit_cost_cents  INTEGER NOT NULL DEFAULT 0,
    discount_cents   INTEGER NOT NULL DEFAULT 0,
    tax_rate_bp      INTEGER NOT NULL DEFAULT 0,
    tax_cents        INTEGER NOT NULL DEFAULT 0,
    total_cents      INTEGER NOT NULL DEFAULT 0,
    position         INTEGER NOT NULL DEFAULT 0
) STRICT;

CREATE INDEX idx_sale_items_sale ON sale_items (sale_id, position);
CREATE INDEX idx_sale_items_product ON sale_items (product_id);

CREATE TABLE payments (
    id           INTEGER PRIMARY KEY AUTOINCREMENT,
    sale_id      INTEGER NOT NULL REFERENCES sales (id) ON DELETE CASCADE,
    method       TEXT    NOT NULL,
    amount_cents INTEGER NOT NULL,
    reference    TEXT    NOT NULL DEFAULT '',
    created_at   TEXT    NOT NULL
) STRICT;

CREATE INDEX idx_payments_sale ON payments (sale_id);

CREATE TABLE payment_methods (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    code        TEXT    NOT NULL UNIQUE,
    name        TEXT    NOT NULL,
    is_cash     INTEGER NOT NULL DEFAULT 0,
    sort_order  INTEGER NOT NULL DEFAULT 0,
    is_active   INTEGER NOT NULL DEFAULT 1
) STRICT;

CREATE TABLE refunds (
    id           INTEGER PRIMARY KEY AUTOINCREMENT,
    sale_id      INTEGER NOT NULL REFERENCES sales (id) ON DELETE CASCADE,
    shift_id     INTEGER REFERENCES shifts (id),
    user_id      INTEGER NOT NULL REFERENCES users (id),
    total_cents  INTEGER NOT NULL,
    method       TEXT    NOT NULL DEFAULT 'cash',
    reason       TEXT    NOT NULL DEFAULT '',
    restock      INTEGER NOT NULL DEFAULT 1,
    created_at   TEXT    NOT NULL
) STRICT;

CREATE TABLE refund_items (
    id            INTEGER PRIMARY KEY AUTOINCREMENT,
    refund_id     INTEGER NOT NULL REFERENCES refunds (id) ON DELETE CASCADE,
    sale_item_id  INTEGER NOT NULL REFERENCES sale_items (id),
    product_id    INTEGER REFERENCES products (id) ON DELETE SET NULL,
    qty           REAL    NOT NULL,
    amount_cents  INTEGER NOT NULL
) STRICT;

CREATE TABLE stock_movements (
    id              INTEGER PRIMARY KEY AUTOINCREMENT,
    product_id      INTEGER NOT NULL REFERENCES products (id) ON DELETE CASCADE,
    kind            TEXT    NOT NULL CHECK (kind IN ('sale', 'refund', 'receive', 'adjust', 'waste', 'count', 'void')),
    qty_delta       REAL    NOT NULL,
    balance_after   REAL    NOT NULL DEFAULT 0,
    unit_cost_cents INTEGER NOT NULL DEFAULT 0,
    ref_type        TEXT    NOT NULL DEFAULT '',
    ref_id          INTEGER,
    note            TEXT    NOT NULL DEFAULT '',
    user_id         INTEGER REFERENCES users (id),
    created_at      TEXT    NOT NULL
) STRICT;

CREATE INDEX idx_stock_movements_product ON stock_movements (product_id, created_at DESC);
CREATE INDEX idx_stock_movements_created ON stock_movements (created_at DESC);

CREATE TABLE purchase_orders (
    id           INTEGER PRIMARY KEY AUTOINCREMENT,
    po_no        TEXT    NOT NULL UNIQUE,
    supplier_id  INTEGER NOT NULL REFERENCES suppliers (id),
    status       TEXT    NOT NULL CHECK (status IN ('draft', 'ordered', 'partial', 'received', 'cancelled')),
    total_cents  INTEGER NOT NULL DEFAULT 0,
    expected_at  TEXT,
    notes        TEXT    NOT NULL DEFAULT '',
    user_id      INTEGER NOT NULL REFERENCES users (id),
    created_at   TEXT    NOT NULL,
    received_at  TEXT
) STRICT;

CREATE INDEX idx_po_status ON purchase_orders (status, created_at DESC);

CREATE TABLE purchase_order_items (
    id              INTEGER PRIMARY KEY AUTOINCREMENT,
    po_id           INTEGER NOT NULL REFERENCES purchase_orders (id) ON DELETE CASCADE,
    product_id      INTEGER NOT NULL REFERENCES products (id),
    qty_ordered     REAL    NOT NULL,
    qty_received    REAL    NOT NULL DEFAULT 0,
    unit_cost_cents INTEGER NOT NULL DEFAULT 0
) STRICT;

CREATE INDEX idx_po_items_po ON purchase_order_items (po_id);

CREATE TABLE audit_log (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    user_id    INTEGER REFERENCES users (id),
    action     TEXT    NOT NULL,
    entity     TEXT    NOT NULL DEFAULT '',
    entity_id  INTEGER,
    detail     TEXT    NOT NULL DEFAULT '',
    created_at TEXT    NOT NULL
) STRICT;

CREATE INDEX idx_audit_created ON audit_log (created_at DESC);

-- Document number counters (receipt numbers, PO numbers).
CREATE TABLE counters (
    name  TEXT PRIMARY KEY,
    value INTEGER NOT NULL DEFAULT 0
) STRICT;
