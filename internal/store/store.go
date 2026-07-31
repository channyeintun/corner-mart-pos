// Package store is the data access layer over the SQLite database.
package store

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/channyeintun/pos/internal/database"
)

// Errors surfaced to handlers so they can pick an HTTP status.
var (
	ErrNotFound  = errors.New("not found")
	ErrConflict  = errors.New("conflict")
	ErrForbidden = errors.New("forbidden")
)

// Store is the entry point for every query in the app.
type Store struct {
	db *database.DB
}

// New wraps a database handle.
func New(db *database.DB) *Store { return &Store{db: db} }

// DB exposes the underlying handle for maintenance tasks.
func (s *Store) DB() *database.DB { return s.db }

// timeLayout is how every timestamp is stored: RFC3339 with milliseconds, UTC.
const timeLayout = "2006-01-02T15:04:05.000Z07:00"

func nowString() string { return time.Now().UTC().Format(timeLayout) }

func formatTime(t time.Time) string { return t.UTC().Format(timeLayout) }

// parseTime accepts the canonical layout plus the shapes SQLite's own date
// functions produce, so hand-written SQL stays usable.
func parseTime(s string) time.Time {
	if s == "" {
		return time.Time{}
	}
	for _, layout := range []string{timeLayout, time.RFC3339Nano, time.RFC3339, "2006-01-02 15:04:05", "2006-01-02"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t
		}
	}
	return time.Time{}
}

// nullTime converts a nullable timestamp column to an optional time.
func nullTime(ns sql.NullString) *time.Time {
	if !ns.Valid || ns.String == "" {
		return nil
	}
	t := parseTime(ns.String)
	if t.IsZero() {
		return nil
	}
	return &t
}

// timeArg renders an optional time for binding, storing NULL for the zero time.
func timeArg(t *time.Time) any {
	if t == nil || t.IsZero() {
		return nil
	}
	return formatTime(*t)
}

// idArg stores NULL rather than 0 so foreign keys stay valid.
func idArg(id int64) any {
	if id == 0 {
		return nil
	}
	return id
}

func nullInt(n sql.NullInt64) int64 {
	if !n.Valid {
		return 0
	}
	return n.Int64
}

func nullStr(n sql.NullString) string {
	if !n.Valid {
		return ""
	}
	return n.String
}

func nullFloat(n sql.NullFloat64) float64 {
	if !n.Valid {
		return 0
	}
	return n.Float64
}

// wrap turns sql.ErrNoRows into ErrNotFound and annotates everything else.
func wrap(op string, err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("%s: %w", op, ErrNotFound)
	}
	msg := err.Error()
	if strings.Contains(msg, "UNIQUE constraint failed") {
		return fmt.Errorf("%s: %w: %s", op, ErrConflict, uniqueField(msg))
	}
	return fmt.Errorf("%s: %w", op, err)
}

// uniqueField extracts "products.sku" from a SQLite unique-violation message.
func uniqueField(msg string) string {
	_, after, ok := strings.Cut(msg, "UNIQUE constraint failed: ")
	if !ok {
		return "duplicate value"
	}
	field := strings.TrimSpace(after)
	if i := strings.IndexAny(field, " \n("); i > 0 {
		field = field[:i]
	}
	if _, col, ok := strings.Cut(field, "."); ok {
		return strings.ReplaceAll(col, "_", " ") + " is already taken"
	}
	return "duplicate value"
}

// boolInt converts a bool to the 0/1 SQLite stores.
func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// DayRange returns the UTC-stored bounds of a local calendar day.
func DayRange(day time.Time) (string, string) {
	start := time.Date(day.Year(), day.Month(), day.Day(), 0, 0, 0, 0, day.Location())
	return formatTime(start), formatTime(start.AddDate(0, 0, 1))
}

// Range returns storage-formatted bounds for an arbitrary window.
func Range(from, to time.Time) (string, string) {
	return formatTime(from), formatTime(to)
}
