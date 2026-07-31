-- Product photographs.
--
-- A table of its own rather than columns on products. Every product list, every
-- register grid render, every report and every scan selects over products, and
-- none of them want image bytes travelling with the row. A join happens only
-- where a picture is actually shown.
--
-- The bytes live in SQLite rather than beside it on disk because the shop's
-- backup story is "copy the one file". An images directory next to the database
-- is a second thing to remember, a second thing to lose, and a way for the two
-- to disagree after a restore. At convenience-store scale — a few hundred
-- products at tens of kilobytes — this is comfortably inside what SQLite reads
-- faster than the filesystem anyway.
--
-- Two renditions, because the register grid shows thirty at once and the
-- product page shows one. Serving the big one to the grid would put a megabyte
-- on the wire for a screen that renders it at 144 points.
CREATE TABLE product_images (
    product_id INTEGER PRIMARY KEY REFERENCES products (id) ON DELETE CASCADE,
    thumb      BLOB    NOT NULL, -- ~256px longest side, for grids and rows
    large      BLOB    NOT NULL, -- ~900px longest side, for the product page
    width      INTEGER NOT NULL, -- of the large rendition
    height     INTEGER NOT NULL,
    byte_size  INTEGER NOT NULL, -- thumb + large together
    hash       TEXT    NOT NULL, -- of the large rendition; the cache buster
    updated_at TEXT    NOT NULL
) STRICT;
