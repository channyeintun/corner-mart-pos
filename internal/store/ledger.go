package store

import (
	"context"
	"database/sql"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/channyeintun/pos/internal/models"
	"github.com/channyeintun/pos/internal/money"
)

// Posting is one side of one movement in a draft entry.
type Posting struct {
	AccountCode string
	Debit       money.Amount
	Credit      money.Amount
	Memo        string
}

// Dr builds a debit posting.
func Dr(code string, amount money.Amount, memo string) Posting {
	return Posting{AccountCode: code, Debit: amount, Memo: memo}
}

// Cr builds a credit posting.
func Cr(code string, amount money.Amount, memo string) Posting {
	return Posting{AccountCode: code, Credit: amount, Memo: memo}
}

// JournalDraft is a transaction waiting to be posted.
type JournalDraft struct {
	OccurredAt time.Time // value time
	SourceType string
	SourceID   int64
	Memo       string
	ReversesID int64
	UserID     int64
	Lines      []Posting
}

// accountCache maps account codes to ids. Accounts change about once a year;
// the postings path runs on every sale, so the lookup is worth caching.
type accountCache struct {
	mu  sync.RWMutex
	ids map[string]int64
}

var accounts accountCache

// InvalidateAccounts drops the cached chart of accounts.
func InvalidateAccounts() {
	accounts.mu.Lock()
	accounts.ids = nil
	accounts.mu.Unlock()
}

// accountID resolves an account code, loading the chart on first use.
func (s *Store) accountID(ctx context.Context, tx *sql.Tx, code string) (int64, error) {
	accounts.mu.RLock()
	if accounts.ids != nil {
		if id, ok := accounts.ids[code]; ok {
			accounts.mu.RUnlock()
			return id, nil
		}
	}
	accounts.mu.RUnlock()

	rows, err := tx.QueryContext(ctx, `SELECT code, id FROM accounts`)
	if err != nil {
		return 0, wrap("load chart of accounts", err)
	}
	defer rows.Close()

	loaded := map[string]int64{}
	for rows.Next() {
		var (
			c  string
			id int64
		)
		if err := rows.Scan(&c, &id); err != nil {
			return 0, wrap("scan account", err)
		}
		loaded[c] = id
	}
	if err := rows.Err(); err != nil {
		return 0, wrap("iterate accounts", err)
	}

	accounts.mu.Lock()
	accounts.ids = loaded
	accounts.mu.Unlock()

	id, ok := loaded[code]
	if !ok {
		return 0, fmt.Errorf("post journal: %w: no account with code %s", ErrConflict, code)
	}
	return id, nil
}

// Post writes a balanced journal entry inside an existing transaction.
//
// Three things are refused here rather than left to a later report: an entry
// whose debits and credits disagree, an entry with fewer than two movements,
// and an entry dated into a period that has already been closed and reported.
func (s *Store) Post(ctx context.Context, tx *sql.Tx, draft JournalDraft) (int64, error) {
	var (
		lines           []Posting
		debits, credits money.Amount
	)
	for _, l := range draft.Lines {
		if l.Debit == 0 && l.Credit == 0 {
			continue // a zero movement carries no information
		}
		if l.Debit < 0 || l.Credit < 0 {
			return 0, fmt.Errorf("post journal: %w: a posting cannot be negative, swap the side instead", ErrConflict)
		}
		if l.Debit != 0 && l.Credit != 0 {
			return 0, fmt.Errorf("post journal: %w: a posting takes one side, not both", ErrConflict)
		}
		debits += l.Debit
		credits += l.Credit
		lines = append(lines, l)
	}

	if len(lines) == 0 {
		return 0, nil // nothing of value moved
	}
	if len(lines) < 2 {
		return 0, fmt.Errorf("post journal: %w: money must move between two accounts", ErrConflict)
	}
	if debits != credits {
		return 0, fmt.Errorf("post journal: %w: debits %s do not equal credits %s",
			ErrConflict, debits, credits)
	}

	occurred := draft.OccurredAt
	if occurred.IsZero() {
		occurred = time.Now()
	}
	if err := s.requireOpenPeriod(ctx, tx, occurred); err != nil {
		return 0, err
	}

	seq, err := nextCounter(ctx, tx, "journal")
	if err != nil {
		return 0, err
	}

	res, err := tx.ExecContext(ctx, `
		INSERT INTO journal_entries (entry_no, occurred_at, created_at, source_type, source_id,
			memo, reverses_id, user_id)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		fmt.Sprintf("J-%06d", seq), formatTime(occurred), nowString(),
		draft.SourceType, idArg(draft.SourceID), draft.Memo, idArg(draft.ReversesID), idArg(draft.UserID))
	if err != nil {
		return 0, wrap("insert journal entry", err)
	}
	entryID, _ := res.LastInsertId()

	stmt, err := tx.PrepareContext(ctx, `
		INSERT INTO journal_lines (entry_id, account_id, debit_cents, credit_cents, memo)
		VALUES (?, ?, ?, ?, ?)`)
	if err != nil {
		return 0, wrap("prepare journal line", err)
	}
	defer stmt.Close()

	for _, l := range lines {
		accountID, err := s.accountID(ctx, tx, l.AccountCode)
		if err != nil {
			return 0, err
		}
		if _, err := stmt.ExecContext(ctx, entryID, accountID, int64(l.Debit), int64(l.Credit), l.Memo); err != nil {
			return 0, wrap("insert journal line", err)
		}
	}
	return entryID, nil
}

// PostStandalone writes an entry in its own transaction.
func (s *Store) PostStandalone(ctx context.Context, draft JournalDraft) (int64, error) {
	var id int64
	err := s.db.Tx(ctx, func(tx *sql.Tx) error {
		var err error
		id, err = s.Post(ctx, tx, draft)
		return err
	})
	return id, err
}

// Reverse posts a compensating entry that mirrors an existing one, linked back
// to it. The original stays in the books; this is how a correction is made,
// because a posted entry is never edited.
func (s *Store) Reverse(ctx context.Context, tx *sql.Tx, entryID int64, occurredAt time.Time, memo string, userID int64) (int64, error) {
	rows, err := tx.QueryContext(ctx, `
		SELECT a.code, l.debit_cents, l.credit_cents, l.memo
		FROM journal_lines l
		JOIN accounts a ON a.id = l.account_id
		WHERE l.entry_id = ?
		ORDER BY l.id`, entryID)
	if err != nil {
		return 0, wrap("load entry to reverse", err)
	}

	var lines []Posting
	for rows.Next() {
		var (
			code          string
			debit, credit int64
			lineMemo      string
		)
		if err := rows.Scan(&code, &debit, &credit, &lineMemo); err != nil {
			rows.Close()
			return 0, wrap("scan line to reverse", err)
		}
		// Swap the sides: what was debited is credited back.
		lines = append(lines, Posting{
			AccountCode: code,
			Debit:       money.Amount(credit),
			Credit:      money.Amount(debit),
			Memo:        lineMemo,
		})
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, wrap("iterate lines to reverse", err)
	}
	if len(lines) == 0 {
		return 0, fmt.Errorf("reverse entry: %w", ErrNotFound)
	}

	var sourceType string
	var sourceID sql.NullInt64
	if err := tx.QueryRowContext(ctx,
		`SELECT source_type, source_id FROM journal_entries WHERE id = ?`, entryID).
		Scan(&sourceType, &sourceID); err != nil {
		return 0, wrap("load entry header to reverse", err)
	}

	return s.Post(ctx, tx, JournalDraft{
		OccurredAt: occurredAt,
		SourceType: sourceType,
		SourceID:   sourceID.Int64,
		Memo:       memo,
		ReversesID: entryID,
		UserID:     userID,
		Lines:      lines,
	})
}

// ReverseEntry posts a compensating entry for one existing entry, in its own
// transaction. Used by an operator correcting a mistake by hand.
func (s *Store) ReverseEntry(ctx context.Context, entryID int64, memo string, userID int64) error {
	return s.db.Tx(ctx, func(tx *sql.Tx) error {
		_, err := s.Reverse(ctx, tx, entryID, time.Now(), memo, userID)
		return err
	})
}

// ReverseBySource reverses whatever was posted for an operational record, for
// example every entry belonging to a sale that is being voided.
func (s *Store) ReverseBySource(ctx context.Context, tx *sql.Tx, sourceType string, sourceID int64, occurredAt time.Time, memo string, userID int64) error {
	rows, err := tx.QueryContext(ctx, `
		SELECT id FROM journal_entries
		WHERE source_type = ? AND source_id = ?
		  AND id NOT IN (SELECT reverses_id FROM journal_entries WHERE reverses_id IS NOT NULL)
		ORDER BY id`, sourceType, sourceID)
	if err != nil {
		return wrap("find entries to reverse", err)
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return wrap("scan entry to reverse", err)
		}
		ids = append(ids, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return wrap("iterate entries to reverse", err)
	}

	for _, id := range ids {
		if _, err := s.Reverse(ctx, tx, id, occurredAt, memo, userID); err != nil {
			return err
		}
	}
	return nil
}

// --- fiscal periods ---------------------------------------------------------

// requireOpenPeriod refuses a posting dated inside a closed period. Once a
// period has been reported to the outside world, backdating into it would make
// last month's numbers move.
func (s *Store) requireOpenPeriod(ctx context.Context, tx *sql.Tx, at time.Time) error {
	day := at.Local().Format("2006-01-02")
	var closed int
	err := tx.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM fiscal_periods
		WHERE status = 'closed' AND ? BETWEEN starts_on AND ends_on`, day).Scan(&closed)
	if err != nil {
		return wrap("check fiscal period", err)
	}
	if closed > 0 {
		return fmt.Errorf("post journal: %w: %s falls in a closed period, post the correction in the current one",
			ErrConflict, day)
	}
	return nil
}

// FiscalPeriods lists reporting periods, newest first.
func (s *Store) FiscalPeriods(ctx context.Context, limit int) ([]models.FiscalPeriod, error) {
	if limit <= 0 {
		limit = 24
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, starts_on, ends_on, status, closed_at, COALESCE(closed_by, 0), notes
		FROM fiscal_periods ORDER BY starts_on DESC LIMIT `+strconv.Itoa(limit))
	if err != nil {
		return nil, wrap("list fiscal periods", err)
	}
	defer rows.Close()

	var out []models.FiscalPeriod
	for rows.Next() {
		var (
			p        models.FiscalPeriod
			starts   string
			ends     string
			closedAt sql.NullString
		)
		if err := rows.Scan(&p.ID, &starts, &ends, &p.Status, &closedAt, &p.ClosedBy, &p.Notes); err != nil {
			return nil, wrap("scan fiscal period", err)
		}
		p.StartsOn = parseTime(starts)
		p.EndsOn = parseTime(ends)
		p.ClosedAt = nullTime(closedAt)
		out = append(out, p)
	}
	return out, wrap("iterate fiscal periods", rows.Err())
}

// ClosePeriod locks a calendar month against further posting.
func (s *Store) ClosePeriod(ctx context.Context, month time.Time, userID int64, notes string) error {
	start := time.Date(month.Year(), month.Month(), 1, 0, 0, 0, 0, time.Local)
	end := start.AddDate(0, 1, -1)
	// The month is not over until its last day is. Comparing against the start
	// of the last day would let today's trading be locked out mid-shift.
	if !start.AddDate(0, 1, 0).Before(time.Now()) {
		return fmt.Errorf("close period: %w: %s has not finished yet",
			ErrConflict, start.Format("January 2006"))
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO fiscal_periods (starts_on, ends_on, status, closed_at, closed_by, notes)
		VALUES (?, ?, 'closed', ?, ?, ?)
		ON CONFLICT (starts_on, ends_on) DO UPDATE
		SET status = 'closed', closed_at = excluded.closed_at, closed_by = excluded.closed_by, notes = excluded.notes`,
		start.Format("2006-01-02"), end.Format("2006-01-02"), nowString(), idArg(userID), notes)
	return wrap("close period", err)
}

// ReopenPeriod unlocks a period. It is an audited exception, not routine.
func (s *Store) ReopenPeriod(ctx context.Context, id int64) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE fiscal_periods SET status = 'open', closed_at = NULL, closed_by = NULL WHERE id = ?`, id)
	return wrap("reopen period", err)
}

// --- chart of accounts ------------------------------------------------------

// Accounts lists the chart of accounts with balances derived from the journal
// for the given window. A zero from/to means all time.
func (s *Store) Accounts(ctx context.Context, from, to *time.Time, includeInactive bool) ([]models.Account, error) {
	where := ""
	args := []any{}
	if from != nil {
		where += " AND e.occurred_at >= ?"
		args = append(args, formatTime(*from))
	}
	if to != nil {
		where += " AND e.occurred_at < ?"
		args = append(args, formatTime(*to))
	}
	activeFilter := ""
	if !includeInactive {
		activeFilter = " WHERE a.is_active = 1"
	}

	rows, err := s.db.QueryContext(ctx, `
		SELECT a.id, a.code, a.name, a.type, a.normal_side, a.description, a.is_system, a.is_active, a.sort_order,
		       COALESCE((SELECT SUM(l.debit_cents) FROM journal_lines l
		                 JOIN journal_entries e ON e.id = l.entry_id
		                 WHERE l.account_id = a.id`+where+`), 0),
		       COALESCE((SELECT SUM(l.credit_cents) FROM journal_lines l
		                 JOIN journal_entries e ON e.id = l.entry_id
		                 WHERE l.account_id = a.id`+where+`), 0)
		FROM accounts a`+activeFilter+`
		ORDER BY a.sort_order, a.code`, append(append([]any{}, args...), args...)...)
	if err != nil {
		return nil, wrap("list accounts", err)
	}
	defer rows.Close()

	var out []models.Account
	for rows.Next() {
		var (
			a               models.Account
			system, active  int
			debits, credits int64
		)
		if err := rows.Scan(&a.ID, &a.Code, &a.Name, &a.Type, &a.NormalSide, &a.Description,
			&system, &active, &a.SortOrder, &debits, &credits); err != nil {
			return nil, wrap("scan account", err)
		}
		a.IsSystem = system == 1
		a.IsActive = active == 1
		a.Debits = money.Amount(debits)
		a.Credits = money.Amount(credits)
		out = append(out, a)
	}
	return out, wrap("iterate accounts", rows.Err())
}

// Account loads one account with its all-time balance.
func (s *Store) Account(ctx context.Context, id int64) (models.Account, error) {
	all, err := s.Accounts(ctx, nil, nil, true)
	if err != nil {
		return models.Account{}, err
	}
	for _, a := range all {
		if a.ID == id {
			return a, nil
		}
	}
	return models.Account{}, fmt.Errorf("load account: %w", ErrNotFound)
}

// SaveAccount inserts or updates a chart-of-accounts line. System accounts
// keep their code and type, because the posting rules depend on them.
func (s *Store) SaveAccount(ctx context.Context, a models.Account) (int64, error) {
	if strings.TrimSpace(a.Code) == "" || strings.TrimSpace(a.Name) == "" {
		return 0, fmt.Errorf("save account: %w: code and name are required", ErrConflict)
	}
	side := a.NormalSide
	if side != "debit" && side != "credit" {
		side = defaultSide(a.Type)
	}
	defer InvalidateAccounts()

	if a.ID == 0 {
		res, err := s.db.ExecContext(ctx, `
			INSERT INTO accounts (code, name, type, normal_side, description, is_system, is_active, sort_order)
			VALUES (?, ?, ?, ?, ?, 0, ?, ?)`,
			strings.TrimSpace(a.Code), strings.TrimSpace(a.Name), a.Type, side,
			a.Description, boolInt(a.IsActive), a.SortOrder)
		if err != nil {
			return 0, wrap("create account", err)
		}
		id, _ := res.LastInsertId()
		return id, nil
	}

	var isSystem int
	if err := s.db.QueryRowContext(ctx, `SELECT is_system FROM accounts WHERE id = ?`, a.ID).Scan(&isSystem); err != nil {
		return 0, wrap("load account", err)
	}
	if isSystem == 1 {
		// Renaming is fine; moving it in the chart is not.
		_, err := s.db.ExecContext(ctx,
			`UPDATE accounts SET name = ?, description = ?, sort_order = ? WHERE id = ?`,
			strings.TrimSpace(a.Name), a.Description, a.SortOrder, a.ID)
		return a.ID, wrap("update system account", err)
	}
	_, err := s.db.ExecContext(ctx, `
		UPDATE accounts SET code = ?, name = ?, type = ?, normal_side = ?, description = ?,
			is_active = ?, sort_order = ? WHERE id = ?`,
		strings.TrimSpace(a.Code), strings.TrimSpace(a.Name), a.Type, side,
		a.Description, boolInt(a.IsActive), a.SortOrder, a.ID)
	return a.ID, wrap("update account", err)
}

// DeleteAccount removes an account that is neither a system account nor used.
func (s *Store) DeleteAccount(ctx context.Context, id int64) error {
	var (
		isSystem int
		used     int
	)
	if err := s.db.QueryRowContext(ctx, `SELECT is_system FROM accounts WHERE id = ?`, id).Scan(&isSystem); err != nil {
		return wrap("load account", err)
	}
	if isSystem == 1 {
		return fmt.Errorf("delete account: %w: the posting rules depend on this account", ErrConflict)
	}
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM journal_lines WHERE account_id = ?`, id).Scan(&used); err != nil {
		return wrap("check account usage", err)
	}
	if used > 0 {
		return fmt.Errorf("delete account: %w: it carries %d postings, deactivate it instead", ErrConflict, used)
	}
	defer InvalidateAccounts()
	_, err := s.db.ExecContext(ctx, `DELETE FROM accounts WHERE id = ?`, id)
	return wrap("delete account", err)
}

func defaultSide(accountType string) string {
	switch accountType {
	case models.AccountAsset, models.AccountExpense:
		return "debit"
	default:
		return "credit"
	}
}

// --- journal ----------------------------------------------------------------

// JournalFilter narrows the journal listing.
type JournalFilter struct {
	From       *time.Time
	To         *time.Time
	SourceType string
	AccountID  int64
	Search     string
	Limit      int
	Offset     int
}

// Journal lists entries with their lines, newest value date first.
func (s *Store) Journal(ctx context.Context, f JournalFilter) ([]models.JournalEntry, error) {
	var (
		clauses []string
		args    []any
	)
	if f.From != nil {
		clauses = append(clauses, "e.occurred_at >= ?")
		args = append(args, formatTime(*f.From))
	}
	if f.To != nil {
		clauses = append(clauses, "e.occurred_at < ?")
		args = append(args, formatTime(*f.To))
	}
	if f.SourceType != "" {
		clauses = append(clauses, "e.source_type = ?")
		args = append(args, f.SourceType)
	}
	if f.AccountID > 0 {
		clauses = append(clauses, "EXISTS (SELECT 1 FROM journal_lines l WHERE l.entry_id = e.id AND l.account_id = ?)")
		args = append(args, f.AccountID)
	}
	if q := strings.TrimSpace(f.Search); q != "" {
		clauses = append(clauses, "(LOWER(e.memo) LIKE ? OR LOWER(e.entry_no) LIKE ?)")
		like := "%" + strings.ToLower(q) + "%"
		args = append(args, like, like)
	}
	where := ""
	if len(clauses) > 0 {
		where = " WHERE " + strings.Join(clauses, " AND ")
	}
	limit := f.Limit
	if limit <= 0 {
		limit = 50
	}

	q := `
		SELECT e.id, e.entry_no, e.occurred_at, e.created_at, e.source_type, COALESCE(e.source_id, 0),
		       e.memo, COALESCE(e.reverses_id, 0), COALESCE(e.user_id, 0), COALESCE(u.name, 'System'),
		       COALESCE((SELECT r.id FROM journal_entries r WHERE r.reverses_id = e.id LIMIT 1), 0)
		FROM journal_entries e
		LEFT JOIN users u ON u.id = e.user_id` + where + `
		ORDER BY e.occurred_at DESC, e.id DESC LIMIT ` + strconv.Itoa(limit)
	if f.Offset > 0 {
		q += " OFFSET " + strconv.Itoa(f.Offset)
	}

	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, wrap("list journal", err)
	}
	defer rows.Close()

	var (
		out []models.JournalEntry
		ids []int64
	)
	for rows.Next() {
		var (
			e          models.JournalEntry
			occurredAt string
			createdAt  string
		)
		if err := rows.Scan(&e.ID, &e.EntryNo, &occurredAt, &createdAt, &e.SourceType, &e.SourceID,
			&e.Memo, &e.ReversesID, &e.UserID, &e.UserName, &e.ReversedBy); err != nil {
			return nil, wrap("scan journal entry", err)
		}
		e.OccurredAt = parseTime(occurredAt)
		e.CreatedAt = parseTime(createdAt)
		out = append(out, e)
		ids = append(ids, e.ID)
	}
	if err := rows.Err(); err != nil {
		return nil, wrap("iterate journal", err)
	}
	if len(out) == 0 {
		return out, nil
	}

	byID := make(map[int64]int, len(out))
	for i, e := range out {
		byID[e.ID] = i
	}
	lineRows, err := s.db.QueryContext(ctx, `
		SELECT l.id, l.entry_id, l.account_id, a.code, a.name, l.debit_cents, l.credit_cents, l.memo
		FROM journal_lines l
		JOIN accounts a ON a.id = l.account_id
		WHERE l.entry_id IN (`+placeholders(len(ids))+`)
		ORDER BY l.id`, int64Args(ids)...)
	if err != nil {
		return nil, wrap("list journal lines", err)
	}
	defer lineRows.Close()

	for lineRows.Next() {
		var (
			l             models.JournalLine
			debit, credit int64
		)
		if err := lineRows.Scan(&l.ID, &l.EntryID, &l.AccountID, &l.AccountCode, &l.AccountName,
			&debit, &credit, &l.Memo); err != nil {
			return nil, wrap("scan journal line", err)
		}
		l.Debit = money.Amount(debit)
		l.Credit = money.Amount(credit)
		if i, ok := byID[l.EntryID]; ok {
			out[i].Lines = append(out[i].Lines, l)
		}
	}
	return out, wrap("iterate journal lines", lineRows.Err())
}

// CountJournal returns how many entries match a filter.
func (s *Store) CountJournal(ctx context.Context, f JournalFilter) (int, error) {
	f.Limit, f.Offset = 1, 0
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM journal_entries`).Scan(&n)
	return n, wrap("count journal", err)
}

func placeholders(n int) string {
	if n <= 0 {
		return "NULL"
	}
	return strings.TrimSuffix(strings.Repeat("?,", n), ",")
}

func int64Args(ids []int64) []any {
	out := make([]any, 0, len(ids))
	for _, id := range ids {
		out = append(out, id)
	}
	return out
}

// --- health -----------------------------------------------------------------

// LedgerHealth is the post-factum invariant sweep. Structure and runtime checks
// stop most problems, but only a periodic sweep catches a bug that already
// shipped, so this is surfaced in the UI rather than hidden in a test.
type LedgerHealth struct {
	TotalDebits   money.Amount
	TotalCredits  money.Amount
	EntryCount    int
	UnbalancedIDs []string
	OrphanLines   int
	EquationGap   money.Amount

	// StockAtCost values the shelves at what each product costs today;
	// StockInLedger is what the ledger says they cost when they were bought.
	// The two diverging is expected — a supplier raising their price revalues
	// the shelf but must not rewrite what past stock actually cost — so this
	// is reported for information and is deliberately not an invariant.
	StockAtCost   money.Amount
	StockInLedger money.Amount

	// products.stock_qty is a cached balance: the truth is the movement ledger,
	// and the column exists so the register does not have to sum it on every
	// scan. DriftingProducts names the products where the two have parted
	// company, which is the only way a cache like that gets caught in the wild.
	DriftingProducts []StockDrift
}

// StockDrift is a product whose stored quantity disagrees with its movements.
type StockDrift struct {
	ProductID int64
	Name      string
	SKU       string
	Stored    float64
	Ledger    float64
}

// OK reports whether every invariant holds.
func (h LedgerHealth) OK() bool {
	return h.TotalDebits == h.TotalCredits &&
		len(h.UnbalancedIDs) == 0 &&
		h.OrphanLines == 0 &&
		h.EquationGap == 0 &&
		len(h.DriftingProducts) == 0
}

// StockGap returns the difference between the two stock valuations.
func (h LedgerHealth) StockGap() money.Amount { return h.StockAtCost - h.StockInLedger }

// CheckLedger sweeps every invariant the books are supposed to hold.
func (s *Store) CheckLedger(ctx context.Context) (LedgerHealth, error) {
	var h LedgerHealth

	var debits, credits int64
	err := s.db.QueryRowContext(ctx,
		`SELECT COALESCE(SUM(debit_cents), 0), COALESCE(SUM(credit_cents), 0) FROM journal_lines`).
		Scan(&debits, &credits)
	if err != nil {
		return h, wrap("sum journal", err)
	}
	h.TotalDebits = money.Amount(debits)
	h.TotalCredits = money.Amount(credits)

	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM journal_entries`).Scan(&h.EntryCount); err != nil {
		return h, wrap("count entries", err)
	}

	// Any single entry that does not balance.
	rows, err := s.db.QueryContext(ctx, `
		SELECT e.entry_no
		FROM journal_entries e
		JOIN journal_lines l ON l.entry_id = e.id
		GROUP BY e.id
		HAVING SUM(l.debit_cents) <> SUM(l.credit_cents)
		LIMIT 20`)
	if err != nil {
		return h, wrap("find unbalanced entries", err)
	}
	for rows.Next() {
		var no string
		if err := rows.Scan(&no); err != nil {
			rows.Close()
			return h, wrap("scan unbalanced entry", err)
		}
		h.UnbalancedIDs = append(h.UnbalancedIDs, no)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return h, wrap("iterate unbalanced entries", err)
	}

	if err := s.db.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM journal_lines l
		LEFT JOIN journal_entries e ON e.id = l.entry_id
		WHERE e.id IS NULL`).Scan(&h.OrphanLines); err != nil {
		return h, wrap("find orphan lines", err)
	}

	// The accounting equation, across all time.
	sheet, err := s.BalanceSheet(ctx, time.Now())
	if err != nil {
		return h, err
	}
	h.EquationGap = sheet.Difference()

	// Both stock valuations, reported side by side for the reader to judge.
	var stockValue, ledgerValue int64
	if err := s.db.QueryRowContext(ctx,
		`SELECT COALESCE(SUM(CAST(ROUND(stock_qty * cost_cents) AS INTEGER)), 0)
		 FROM products WHERE track_stock = 1`).Scan(&stockValue); err != nil {
		return h, wrap("sum stock value", err)
	}
	if err := s.db.QueryRowContext(ctx, `
		SELECT COALESCE(SUM(l.debit_cents - l.credit_cents), 0)
		FROM journal_lines l JOIN accounts a ON a.id = l.account_id
		WHERE a.code = ?`, models.AcctInventory).Scan(&ledgerValue); err != nil {
		return h, wrap("sum inventory account", err)
	}
	h.StockAtCost = money.Amount(stockValue)
	h.StockInLedger = money.Amount(ledgerValue)

	// Every product whose cached quantity has parted company with the sum of
	// its movements. A tolerance of a thousandth absorbs float representation
	// of weighed quantities without hiding a real discrepancy.
	driftRows, err := s.db.QueryContext(ctx, `
		SELECT p.id, p.name, p.sku, p.stock_qty,
		       COALESCE((SELECT SUM(m.qty_delta) FROM stock_movements m WHERE m.product_id = p.id), 0)
		FROM products p
		WHERE p.track_stock = 1
		  AND ABS(p.stock_qty - COALESCE((SELECT SUM(m.qty_delta) FROM stock_movements m
		                                  WHERE m.product_id = p.id), 0)) > 0.001
		ORDER BY p.name LIMIT 20`)
	if err != nil {
		return h, wrap("find stock drift", err)
	}
	defer driftRows.Close()
	for driftRows.Next() {
		var d StockDrift
		if err := driftRows.Scan(&d.ProductID, &d.Name, &d.SKU, &d.Stored, &d.Ledger); err != nil {
			return h, wrap("scan stock drift", err)
		}
		h.DriftingProducts = append(h.DriftingProducts, d)
	}
	return h, wrap("iterate stock drift", driftRows.Err())
}
