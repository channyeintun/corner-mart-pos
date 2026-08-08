package store

import (
	"context"
	"database/sql"
	"strconv"
	"strings"
	"sync"

	"github.com/channyeintun/pos/internal/money"
)

// Setting keys. Anything the shop owner can change lives here.
const (
	KeyStoreName     = "store_name"
	KeyStoreAddress  = "store_address"
	KeyStorePhone    = "store_phone"
	KeyStoreTaxID    = "store_tax_id"
	KeyCurrency      = "currency_symbol"
	KeyCurrencyCode  = "currency_code"
	KeyTaxInclusive  = "tax_inclusive"
	KeyReceiptHeader = "receipt_header"
	KeyReceiptFooter = "receipt_footer"
	KeyLowStockAlert = "low_stock_alert"
	KeyLoyaltyRate   = "loyalty_points_per_unit"
	KeyRoundCash     = "round_cash_to"
	KeyRequireShift  = "require_shift"
	KeyAgePromptAge  = "default_min_age"
	KeyReceiptPrefix = "receipt_prefix"
	KeyLanguage      = "language"

	// How the reorder worksheet reads the past and how far ahead it buys.
	KeyReplenishWindow = "replenish_window_days"
	KeyReplenishLead   = "replenish_lead_days"
	KeyReplenishCover  = "replenish_cover_days"
)

// Settings is the typed view of the settings table used across the app.
type Settings struct {
	StoreName     string
	StoreAddress  string
	StorePhone    string
	StoreTaxID    string
	Currency      string
	CurrencyCode  string
	TaxInclusive  bool
	ReceiptHeader string
	ReceiptFooter string
	ReceiptPrefix string
	LowStockAlert bool
	LoyaltyRate   float64      // points earned per major currency unit spent
	RoundCashTo   money.Amount // cash rounding increment, 0 = none
	RequireShift  bool
	DefaultMinAge int
	Language      string // default interface language; a till can override it locally

	// Replenishment. Three numbers, all in days, because that is how a
	// shopkeeper thinks about deliveries: how far back to read sales, how long
	// the supplier takes, and how much shelf life to buy each time.
	ReplenishWindowDays int
	ReplenishLeadDays   int
	ReplenishCoverDays  int

	raw map[string]string
}

// Get returns a raw setting value.
func (s Settings) Get(key string) string { return s.raw[key] }

// settingsCache keeps the current settings in memory; every page render reads
// them and they change rarely.
type settingsCache struct {
	mu    sync.RWMutex
	value *Settings
}

var cache settingsCache

// Settings loads the store configuration, using a process-wide cache.
func (s *Store) Settings(ctx context.Context) (Settings, error) {
	cache.mu.RLock()
	cached := cache.value
	cache.mu.RUnlock()
	if cached != nil {
		return *cached, nil
	}

	rows, err := s.db.QueryContext(ctx, `SELECT key, value FROM settings`)
	if err != nil {
		return Settings{}, wrap("load settings", err)
	}
	defer rows.Close()

	raw := map[string]string{}
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return Settings{}, wrap("scan setting", err)
		}
		raw[k] = v
	}
	if err := rows.Err(); err != nil {
		return Settings{}, wrap("iterate settings", err)
	}

	out := buildSettings(raw)
	cache.mu.Lock()
	cache.value = &out
	cache.mu.Unlock()
	return out, nil
}

func buildSettings(raw map[string]string) Settings {
	get := func(key, fallback string) string {
		if v, ok := raw[key]; ok && v != "" {
			return v
		}
		return fallback
	}
	asBool := func(key string, fallback bool) bool {
		v, ok := raw[key]
		if !ok || v == "" {
			return fallback
		}
		b, err := strconv.ParseBool(v)
		if err != nil {
			return fallback
		}
		return b
	}
	asFloat := func(key string, fallback float64) float64 {
		f, err := strconv.ParseFloat(strings.TrimSpace(raw[key]), 64)
		if err != nil {
			return fallback
		}
		return f
	}
	asInt := func(key string, fallback int) int {
		n, err := strconv.Atoi(strings.TrimSpace(raw[key]))
		if err != nil {
			return fallback
		}
		return n
	}

	return Settings{
		StoreName:     get(KeyStoreName, "My Store"),
		StoreAddress:  get(KeyStoreAddress, ""),
		StorePhone:    get(KeyStorePhone, ""),
		StoreTaxID:    get(KeyStoreTaxID, ""),
		Currency:      get(KeyCurrency, "$"),
		CurrencyCode:  get(KeyCurrencyCode, "USD"),
		TaxInclusive:  asBool(KeyTaxInclusive, false),
		ReceiptHeader: get(KeyReceiptHeader, ""),
		ReceiptFooter: get(KeyReceiptFooter, "Thank you, please come again!"),
		ReceiptPrefix: get(KeyReceiptPrefix, "R"),
		LowStockAlert: asBool(KeyLowStockAlert, true),
		LoyaltyRate:   asFloat(KeyLoyaltyRate, 1),
		RoundCashTo:   money.Amount(asInt(KeyRoundCash, 0)),
		RequireShift:  asBool(KeyRequireShift, true),
		DefaultMinAge: asInt(KeyAgePromptAge, 21),
		Language:      get(KeyLanguage, "en"),

		// Clamped, not merely defaulted: a zero window would divide by zero
		// working out a sales rate, and a zero lead time would tell the owner
		// a delivery arrives the instant it is ordered.
		ReplenishWindowDays: clampInt(asInt(KeyReplenishWindow, 30), 7, 365),
		ReplenishLeadDays:   clampInt(asInt(KeyReplenishLead, 3), 0, 60),
		ReplenishCoverDays:  clampInt(asInt(KeyReplenishCover, 14), 1, 180),

		raw: raw,
	}
}

func clampInt(v, low, high int) int {
	if v < low {
		return low
	}
	if v > high {
		return high
	}
	return v
}

// SaveSettings upserts the given key/value pairs and invalidates the cache.
func (s *Store) SaveSettings(ctx context.Context, values map[string]string) error {
	err := s.db.Tx(ctx, func(tx *sql.Tx) error {
		stmt, err := tx.PrepareContext(ctx, `
			INSERT INTO settings (key, value) VALUES (?, ?)
			ON CONFLICT (key) DO UPDATE SET value = excluded.value`)
		if err != nil {
			return err
		}
		defer stmt.Close()
		for k, v := range values {
			if _, err := stmt.ExecContext(ctx, k, v); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return wrap("save settings", err)
	}
	InvalidateSettings()
	return nil
}

// InvalidateSettings drops the cached settings so the next read reloads them.
func InvalidateSettings() {
	cache.mu.Lock()
	cache.value = nil
	cache.mu.Unlock()
}
