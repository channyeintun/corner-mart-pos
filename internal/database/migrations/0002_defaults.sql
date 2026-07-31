-- Out-of-the-box configuration so a fresh install can sell immediately.

INSERT INTO settings (key, value) VALUES
    ('store_name',              'Corner Mart'),
    ('store_address',           '128 Bayview Road'),
    ('store_phone',             ''),
    ('store_tax_id',            ''),
    ('currency_symbol',         '$'),
    ('currency_code',           'USD'),
    ('tax_inclusive',           'false'),
    ('receipt_header',          ''),
    ('receipt_footer',          'Thank you — see you next time!'),
    ('receipt_prefix',          'R'),
    ('low_stock_alert',         'true'),
    ('loyalty_points_per_unit', '1'),
    ('round_cash_to',           '0'),
    ('require_shift',           'true'),
    ('default_min_age',         '21');

INSERT INTO payment_methods (code, name, is_cash, sort_order, is_active) VALUES
    ('cash',   'Cash',        1, 1, 1),
    ('card',   'Card',        0, 2, 1),
    ('mobile', 'Mobile pay',  0, 3, 1),
    ('voucher','Voucher',     0, 4, 1);

INSERT INTO tax_rates (name, rate_bp, is_default) VALUES
    ('Standard 8.25%', 825, 1),
    ('Food 0%',          0, 0),
    ('Reduced 4%',     400, 0);

INSERT INTO categories (name, color, icon, sort_order, is_active) VALUES
    ('Hot Food & Coffee', '#f97316', '☕', 1, 1),
    ('Drinks',            '#0ea5e9', '🥤', 2, 1),
    ('Snacks',            '#eab308', '🍿', 3, 1),
    ('Confectionery',     '#ec4899', '🍫', 4, 1),
    ('Grocery',           '#22c55e', '🛒', 5, 1),
    ('Chilled & Frozen',  '#06b6d4', '🧊', 6, 1),
    ('Bakery',            '#d97706', '🥐', 7, 1),
    ('Tobacco',           '#78716c', '🚬', 8, 1),
    ('Beer & Wine',       '#7c3aed', '🍺', 9, 1),
    ('Household',         '#64748b', '🧻', 10, 1),
    ('Health & Beauty',   '#14b8a6', '💊', 11, 1),
    ('Newspapers',        '#94a3b8', '📰', 12, 1);
