-- Double-entry accounting.
--
-- Design rules, in the order they matter:
--
--   1. A balance is never stored. Every figure in every report is derived by
--      summing journal lines. A stored balance is a cache that can disagree
--      with the truth, and when it does there is no way to tell which is wrong.
--   2. Every movement has a source and a destination. Money entering or
--      leaving the shop still moves between two accounts, so it can never
--      appear from nowhere.
--   3. Posted records are immutable. The triggers below make that structural
--      rather than a rule someone has to remember. Corrections are new,
--      linked, compensating entries.
--   4. Value time and booking time are separate columns. Collapsing them is
--      not recoverable later, and reports need to name which one they use.

CREATE TABLE accounts (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    code        TEXT    NOT NULL UNIQUE,
    name        TEXT    NOT NULL,
    type        TEXT    NOT NULL CHECK (type IN ('asset', 'liability', 'equity', 'income', 'expense')),
    -- The side on which this account increases. Normally implied by type, but
    -- contra accounts (sales discounts) invert it, so it is stated explicitly.
    normal_side TEXT    NOT NULL CHECK (normal_side IN ('debit', 'credit')),
    description TEXT    NOT NULL DEFAULT '',
    -- System accounts are referenced by the posting rules and cannot be deleted.
    is_system   INTEGER NOT NULL DEFAULT 0,
    is_active   INTEGER NOT NULL DEFAULT 1,
    sort_order  INTEGER NOT NULL DEFAULT 0
) STRICT;

CREATE INDEX idx_accounts_type ON accounts (type, code);

-- A period, once closed, has been reported to the outside world. Nothing may
-- be posted into it afterwards — including a backdated correction.
CREATE TABLE fiscal_periods (
    id        INTEGER PRIMARY KEY AUTOINCREMENT,
    starts_on TEXT    NOT NULL,
    ends_on   TEXT    NOT NULL,
    status    TEXT    NOT NULL CHECK (status IN ('open', 'closed')),
    closed_at TEXT,
    closed_by INTEGER REFERENCES users (id),
    notes     TEXT    NOT NULL DEFAULT '',
    UNIQUE (starts_on, ends_on)
) STRICT;

CREATE TABLE journal_entries (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    entry_no    TEXT    NOT NULL UNIQUE,
    -- Value time: when the transaction economically happened.
    occurred_at TEXT    NOT NULL,
    -- Booking time: when we wrote it down. Differs on backfills and corrections.
    created_at  TEXT    NOT NULL,
    -- What caused this, so any number can be traced back to the till.
    source_type TEXT    NOT NULL DEFAULT '',
    source_id   INTEGER,
    memo        TEXT    NOT NULL DEFAULT '',
    -- Set when this entry reverses another. Immutability means corrections are
    -- posted, never edited, and the link is what lets a report tell real
    -- activity apart from cleanup.
    reverses_id INTEGER REFERENCES journal_entries (id),
    user_id     INTEGER REFERENCES users (id)
) STRICT;

CREATE INDEX idx_journal_occurred ON journal_entries (occurred_at DESC);
CREATE INDEX idx_journal_source ON journal_entries (source_type, source_id);
CREATE INDEX idx_journal_reverses ON journal_entries (reverses_id);

CREATE TABLE journal_lines (
    id           INTEGER PRIMARY KEY AUTOINCREMENT,
    entry_id     INTEGER NOT NULL REFERENCES journal_entries (id),
    account_id   INTEGER NOT NULL REFERENCES accounts (id),
    debit_cents  INTEGER NOT NULL DEFAULT 0,
    credit_cents INTEGER NOT NULL DEFAULT 0,
    memo         TEXT    NOT NULL DEFAULT '',
    CHECK (debit_cents >= 0 AND credit_cents >= 0),
    -- Exactly one side carries the amount. A line that is neither, or both,
    -- is meaningless.
    CHECK ((debit_cents = 0) <> (credit_cents = 0))
) STRICT;

CREATE INDEX idx_journal_lines_entry ON journal_lines (entry_id);
CREATE INDEX idx_journal_lines_account ON journal_lines (account_id);

-- Immutability by construction. The application exposes no way to amend a
-- posting, but the database refuses regardless of what the application does.
CREATE TRIGGER journal_entries_immutable_update BEFORE UPDATE ON journal_entries
BEGIN
    SELECT RAISE(ABORT, 'journal entries are immutable: post a reversing entry instead');
END;

CREATE TRIGGER journal_entries_immutable_delete BEFORE DELETE ON journal_entries
BEGIN
    SELECT RAISE(ABORT, 'journal entries are immutable: post a reversing entry instead');
END;

CREATE TRIGGER journal_lines_immutable_update BEFORE UPDATE ON journal_lines
BEGIN
    SELECT RAISE(ABORT, 'journal lines are immutable: post a reversing entry instead');
END;

CREATE TRIGGER journal_lines_immutable_delete BEFORE DELETE ON journal_lines
BEGIN
    SELECT RAISE(ABORT, 'journal lines are immutable: post a reversing entry instead');
END;

-- --- accounts payable ------------------------------------------------------

CREATE TABLE supplier_invoices (
    id           INTEGER PRIMARY KEY AUTOINCREMENT,
    invoice_no   TEXT    NOT NULL UNIQUE,
    supplier_id  INTEGER NOT NULL REFERENCES suppliers (id),
    po_id        INTEGER REFERENCES purchase_orders (id),
    issued_on    TEXT    NOT NULL,
    due_on       TEXT    NOT NULL,
    total_cents  INTEGER NOT NULL DEFAULT 0,
    paid_cents   INTEGER NOT NULL DEFAULT 0,
    status       TEXT    NOT NULL CHECK (status IN ('open', 'part_paid', 'paid', 'cancelled')),
    reference    TEXT    NOT NULL DEFAULT '',
    notes        TEXT    NOT NULL DEFAULT '',
    created_at   TEXT    NOT NULL
) STRICT;

CREATE INDEX idx_supplier_invoices_status ON supplier_invoices (status, due_on);
CREATE INDEX idx_supplier_invoices_supplier ON supplier_invoices (supplier_id);

CREATE TABLE supplier_payments (
    id           INTEGER PRIMARY KEY AUTOINCREMENT,
    invoice_id   INTEGER NOT NULL REFERENCES supplier_invoices (id),
    supplier_id  INTEGER NOT NULL REFERENCES suppliers (id),
    amount_cents INTEGER NOT NULL,
    paid_on      TEXT    NOT NULL,
    method       TEXT    NOT NULL DEFAULT 'cash',
    reference    TEXT    NOT NULL DEFAULT '',
    user_id      INTEGER REFERENCES users (id),
    created_at   TEXT    NOT NULL
) STRICT;

CREATE INDEX idx_supplier_payments_invoice ON supplier_payments (invoice_id);

-- --- expenses --------------------------------------------------------------

CREATE TABLE expenses (
    id           INTEGER PRIMARY KEY AUTOINCREMENT,
    reference    TEXT    NOT NULL DEFAULT '',
    account_id   INTEGER NOT NULL REFERENCES accounts (id),
    supplier_id  INTEGER REFERENCES suppliers (id),
    spent_on     TEXT    NOT NULL,
    amount_cents INTEGER NOT NULL,
    tax_cents    INTEGER NOT NULL DEFAULT 0,
    method       TEXT    NOT NULL DEFAULT 'cash',
    memo         TEXT    NOT NULL DEFAULT '',
    user_id      INTEGER REFERENCES users (id),
    created_at   TEXT    NOT NULL
) STRICT;

CREATE INDEX idx_expenses_spent_on ON expenses (spent_on DESC);
CREATE INDEX idx_expenses_account ON expenses (account_id);

-- --- links from operational records to their postings ----------------------

-- A refund needs its tax and cost split recorded so the reversing posting can
-- put each part back on the account it came from.
ALTER TABLE refunds ADD COLUMN tax_cents INTEGER NOT NULL DEFAULT 0;
ALTER TABLE refunds ADD COLUMN cost_cents INTEGER NOT NULL DEFAULT 0;

-- Which ledger account a tender lands in.
ALTER TABLE payment_methods ADD COLUMN account_code TEXT NOT NULL DEFAULT '1000';

-- --- chart of accounts -----------------------------------------------------

INSERT INTO accounts (code, name, type, normal_side, description, is_system, sort_order) VALUES
    ('1000', 'Cash in drawer',       'asset',     'debit',  'Notes and coin in the till',                  1, 10),
    ('1005', 'Cash float and safe',  'asset',     'debit',  'Cash held outside the drawer',                1, 20),
    ('1010', 'Card settlement',      'asset',     'debit',  'Card takings not yet in the bank',            1, 30),
    ('1020', 'Mobile pay settlement','asset',     'debit',  'Mobile takings not yet in the bank',          1, 40),
    ('1090', 'Other tender clearing','asset',     'debit',  'Any tender without its own account',          1, 50),
    ('1100', 'Accounts receivable',  'asset',     'debit',  'Owed to the shop by customers',               1, 60),
    ('1200', 'Inventory',            'asset',     'debit',  'Stock on the shelves, valued at cost',        1, 70),

    ('2000', 'Accounts payable',     'liability', 'credit', 'Owed by the shop to suppliers',               1, 110),
    ('2100', 'Sales tax payable',    'liability', 'credit', 'Tax collected and owed to the tax office',    1, 120),
    ('2200', 'Voucher liability',    'liability', 'credit', 'Vouchers sold and not yet redeemed',          1, 130),

    ('3000', 'Owner capital',        'equity',    'credit', 'Money and stock the owner put in',            1, 210),
    ('3900', 'Retained earnings',    'equity',    'credit', 'Profit kept in the business',                 1, 220),

    ('4000', 'Sales revenue',        'income',    'credit', 'Goods sold, before tax',                      1, 310),
    ('4100', 'Sales discounts',      'income',    'debit',  'Discounts given, reducing revenue',           1, 320),

    ('5000', 'Cost of goods sold',   'expense',   'debit',  'What the goods sold cost the shop',           1, 410),
    ('5100', 'Stock waste',          'expense',   'debit',  'Spoilage, breakage, and out-of-date stock',   1, 420),
    ('5200', 'Stock adjustments',    'expense',   'debit',  'Differences found by counting the shelves',   1, 430),
    ('6000', 'Rent',                 'expense',   'debit',  '',                                            0, 510),
    ('6100', 'Utilities',            'expense',   'debit',  'Electricity, water, refuse, internet',        0, 520),
    ('6200', 'Wages',                'expense',   'debit',  '',                                            0, 530),
    ('6300', 'Store supplies',       'expense',   'debit',  'Bags, receipt rolls, cleaning',               0, 540),
    ('6400', 'Bank and card fees',   'expense',   'debit',  '',                                            0, 550),
    ('6500', 'Repairs and upkeep',   'expense',   'debit',  '',                                            0, 560),
    ('6900', 'Other operating costs','expense',   'debit',  '',                                            0, 590),
    ('7000', 'Cash over and short',  'expense',   'debit',  'Drawer variance found at close',              1, 610);

UPDATE payment_methods SET account_code = '1010' WHERE code = 'card';
UPDATE payment_methods SET account_code = '1020' WHERE code = 'mobile';
UPDATE payment_methods SET account_code = '2200' WHERE code = 'voucher';
