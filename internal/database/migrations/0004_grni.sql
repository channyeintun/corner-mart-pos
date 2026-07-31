-- Goods received, not yet invoiced.
--
-- Stock can arrive two ways. Against a purchase order it comes with an invoice,
-- so it belongs in accounts payable and the payables report can tie to it line
-- for line. Booked in by hand at the shelf — a delivery someone accepted
-- without paperwork — there is no invoice to tie to, and crediting payables
-- would make the account disagree with the list of invoices behind it.
--
-- That difference is what this account is for: it holds what has arrived and
-- not yet been billed, so accounts payable always means "invoices we have".

INSERT INTO accounts (code, name, type, normal_side, description, is_system, sort_order) VALUES
    ('2050', 'Goods received not invoiced', 'liability', 'credit',
     'Stock booked in without a supplier invoice behind it yet', 1, 115);
