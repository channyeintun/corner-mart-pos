package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/channyeintun/pos/internal/models"
)

const userColumns = `id, name, username, role, color, is_active, pin_hash <> '', created_at`

func scanUser(sc interface{ Scan(...any) error }) (models.User, error) {
	var (
		u         models.User
		active    int
		hasPIN    int
		createdAt string
	)
	if err := sc.Scan(&u.ID, &u.Name, &u.Username, &u.Role, &u.Color, &active, &hasPIN, &createdAt); err != nil {
		return models.User{}, err
	}
	u.IsActive = active == 1
	u.HasPIN = hasPIN == 1
	u.CreatedAt = parseTime(createdAt)
	return u, nil
}

// Users lists staff, optionally including deactivated accounts.
func (s *Store) Users(ctx context.Context, includeInactive bool) ([]models.User, error) {
	q := `SELECT ` + userColumns + ` FROM users`
	if !includeInactive {
		q += ` WHERE is_active = 1`
	}
	q += ` ORDER BY is_active DESC, name`

	rows, err := s.db.QueryContext(ctx, q)
	if err != nil {
		return nil, wrap("list users", err)
	}
	defer rows.Close()

	var out []models.User
	for rows.Next() {
		u, err := scanUser(rows)
		if err != nil {
			return nil, wrap("scan user", err)
		}
		out = append(out, u)
	}
	return out, wrap("iterate users", rows.Err())
}

// User loads one staff member by ID.
func (s *Store) User(ctx context.Context, id int64) (models.User, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+userColumns+` FROM users WHERE id = ?`, id)
	u, err := scanUser(row)
	return u, wrap("load user", err)
}

// UserCount returns how many accounts exist, used to detect first-run setup.
func (s *Store) UserCount(ctx context.Context) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM users`).Scan(&n)
	return n, wrap("count users", err)
}

// NewUser carries the fields needed to create or update an account.
type NewUser struct {
	Name     string
	Username string
	Role     string
	Color    string
	Password string
	PIN      string
	IsActive bool
}

// CreateUser inserts a staff account, hashing the password and PIN.
func (s *Store) CreateUser(ctx context.Context, in NewUser) (models.User, error) {
	if strings.TrimSpace(in.Name) == "" {
		return models.User{}, fmt.Errorf("create user: %w: name is required", ErrConflict)
	}
	if strings.TrimSpace(in.Username) == "" {
		return models.User{}, fmt.Errorf("create user: %w: username is required", ErrConflict)
	}
	if !validRole(in.Role) {
		return models.User{}, fmt.Errorf("create user: %w: unknown role %q", ErrConflict, in.Role)
	}

	var passwordHash, pinHash string
	if in.Password != "" {
		h, err := hash(in.Password)
		if err != nil {
			return models.User{}, err
		}
		passwordHash = h
	}
	if in.PIN != "" {
		if err := validatePIN(in.PIN); err != nil {
			return models.User{}, err
		}
		h, err := hash(in.PIN)
		if err != nil {
			return models.User{}, err
		}
		pinHash = h
	}

	now := nowString()
	res, err := s.db.ExecContext(ctx, `
		INSERT INTO users (name, username, pin_hash, password_hash, role, color, is_active, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		strings.TrimSpace(in.Name), strings.ToLower(strings.TrimSpace(in.Username)),
		pinHash, passwordHash, in.Role, in.Color, boolInt(in.IsActive), now, now)
	if err != nil {
		return models.User{}, wrap("create user", err)
	}
	id, _ := res.LastInsertId()
	return s.User(ctx, id)
}

// UpdateUser changes profile fields, and credentials when supplied.
func (s *Store) UpdateUser(ctx context.Context, id int64, in NewUser) error {
	if !validRole(in.Role) {
		return fmt.Errorf("update user: %w: unknown role %q", ErrConflict, in.Role)
	}
	sets := []string{"name = ?", "username = ?", "role = ?", "color = ?", "is_active = ?", "updated_at = ?"}
	args := []any{
		strings.TrimSpace(in.Name), strings.ToLower(strings.TrimSpace(in.Username)),
		in.Role, in.Color, boolInt(in.IsActive), nowString(),
	}
	if in.Password != "" {
		h, err := hash(in.Password)
		if err != nil {
			return err
		}
		sets = append(sets, "password_hash = ?")
		args = append(args, h)
	}
	if in.PIN != "" {
		if err := validatePIN(in.PIN); err != nil {
			return err
		}
		h, err := hash(in.PIN)
		if err != nil {
			return err
		}
		sets = append(sets, "pin_hash = ?")
		args = append(args, h)
	}
	args = append(args, id)

	res, err := s.db.ExecContext(ctx, `UPDATE users SET `+strings.Join(sets, ", ")+` WHERE id = ?`, args...)
	if err != nil {
		return wrap("update user", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("update user: %w", ErrNotFound)
	}
	return nil
}

// SetUserActive enables or disables an account. Accounts are never deleted so
// their sales history keeps a valid owner.
func (s *Store) SetUserActive(ctx context.Context, id int64, active bool) error {
	if !active {
		var admins int
		err := s.db.QueryRowContext(ctx,
			`SELECT COUNT(*) FROM users WHERE role = 'admin' AND is_active = 1 AND id <> ?`, id).Scan(&admins)
		if err != nil {
			return wrap("count admins", err)
		}
		var role string
		if err := s.db.QueryRowContext(ctx, `SELECT role FROM users WHERE id = ?`, id).Scan(&role); err != nil {
			return wrap("load user role", err)
		}
		if role == models.RoleAdmin && admins == 0 {
			return fmt.Errorf("deactivate user: %w: the last admin account must stay active", ErrConflict)
		}
	}
	_, err := s.db.ExecContext(ctx,
		`UPDATE users SET is_active = ?, updated_at = ? WHERE id = ?`, boolInt(active), nowString(), id)
	return wrap("set user active", err)
}

// AuthenticatePassword verifies a username/password pair.
func (s *Store) AuthenticatePassword(ctx context.Context, username, password string) (models.User, error) {
	var (
		id   int64
		hash string
	)
	err := s.db.QueryRowContext(ctx,
		`SELECT id, password_hash FROM users WHERE username = ? AND is_active = 1`,
		strings.ToLower(strings.TrimSpace(username))).Scan(&id, &hash)
	if errors.Is(err, sql.ErrNoRows) {
		// Spend the same time as a real comparison so a missing username and a
		// wrong password are indistinguishable from the outside.
		bcrypt.CompareHashAndPassword([]byte("$2a$12$eImiTXuWVxfM37uY4JANjQ=="), []byte(password))
		return models.User{}, fmt.Errorf("authenticate: %w", ErrForbidden)
	}
	if err != nil {
		return models.User{}, wrap("authenticate", err)
	}
	if hash == "" || bcrypt.CompareHashAndPassword([]byte(hash), []byte(password)) != nil {
		return models.User{}, fmt.Errorf("authenticate: %w", ErrForbidden)
	}
	return s.User(ctx, id)
}

// AuthenticatePIN verifies a cashier PIN against every active account that has
// one. PINs are short, so this is a lookup by secret rather than by name.
func (s *Store) AuthenticatePIN(ctx context.Context, pin string) (models.User, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, pin_hash FROM users WHERE is_active = 1 AND pin_hash <> ''`)
	if err != nil {
		return models.User{}, wrap("authenticate pin", err)
	}
	defer rows.Close()

	var match int64
	for rows.Next() {
		var (
			id   int64
			hash string
		)
		if err := rows.Scan(&id, &hash); err != nil {
			return models.User{}, wrap("scan pin", err)
		}
		if bcrypt.CompareHashAndPassword([]byte(hash), []byte(pin)) == nil {
			match = id
			// Keep going: draining the rows keeps the timing flat regardless of
			// which account matched.
		}
	}
	if err := rows.Err(); err != nil {
		return models.User{}, wrap("iterate pins", err)
	}
	if match == 0 {
		return models.User{}, fmt.Errorf("authenticate pin: %w", ErrForbidden)
	}
	return s.User(ctx, match)
}

func validRole(role string) bool {
	switch role {
	case models.RoleAdmin, models.RoleManager, models.RoleCashier:
		return true
	}
	return false
}

func validatePIN(pin string) error {
	if len(pin) < 4 || len(pin) > 8 {
		return fmt.Errorf("%w: PIN must be 4 to 8 digits", ErrConflict)
	}
	for _, r := range pin {
		if r < '0' || r > '9' {
			return fmt.Errorf("%w: PIN must contain digits only", ErrConflict)
		}
	}
	return nil
}

func hash(secret string) (string, error) {
	b, err := bcrypt.GenerateFromPassword([]byte(secret), bcrypt.DefaultCost)
	if err != nil {
		return "", fmt.Errorf("hash secret: %w", err)
	}
	return string(b), nil
}

// --- sessions ---------------------------------------------------------------

// CreateSession issues a signed-in session token for a user.
func (s *Store) CreateSession(ctx context.Context, userID int64, ttl time.Duration) (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("generate session token: %w", err)
	}
	token := base64.RawURLEncoding.EncodeToString(buf)
	now := time.Now().UTC()
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO sessions (token, user_id, created_at, expires_at) VALUES (?, ?, ?, ?)`,
		token, userID, formatTime(now), formatTime(now.Add(ttl)))
	if err != nil {
		return "", wrap("create session", err)
	}
	return token, nil
}

// SessionUser resolves a session token to its user, rejecting expired tokens.
func (s *Store) SessionUser(ctx context.Context, token string) (models.User, error) {
	if token == "" {
		return models.User{}, fmt.Errorf("session: %w", ErrNotFound)
	}
	row := s.db.QueryRowContext(ctx, `
		SELECT u.id, u.name, u.username, u.role, u.color, u.is_active, u.pin_hash <> '', u.created_at
		FROM sessions s
		JOIN users u ON u.id = s.user_id
		WHERE s.token = ? AND s.expires_at > ? AND u.is_active = 1`,
		token, nowString())
	u, err := scanUser(row)
	return u, wrap("session user", err)
}

// DeleteSession signs a user out.
func (s *Store) DeleteSession(ctx context.Context, token string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM sessions WHERE token = ?`, token)
	return wrap("delete session", err)
}

// PurgeSessions removes expired sessions.
func (s *Store) PurgeSessions(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM sessions WHERE expires_at <= ?`, nowString())
	return wrap("purge sessions", err)
}

// --- audit ------------------------------------------------------------------

// Audit records a notable action.
func (s *Store) Audit(ctx context.Context, userID int64, action, entity string, entityID int64, detail string) {
	// Audit writes must never break the operation they describe.
	_, _ = s.db.ExecContext(ctx,
		`INSERT INTO audit_log (user_id, action, entity, entity_id, detail, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
		idArg(userID), action, entity, idArg(entityID), detail, nowString())
}

// AuditLog returns the most recent audit entries.
func (s *Store) AuditLog(ctx context.Context, limit int) ([]models.AuditEntry, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT a.id, COALESCE(a.user_id, 0), COALESCE(u.name, 'System'), a.action, a.entity,
		       COALESCE(a.entity_id, 0), a.detail, a.created_at
		FROM audit_log a
		LEFT JOIN users u ON u.id = a.user_id
		ORDER BY a.id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, wrap("list audit", err)
	}
	defer rows.Close()

	var out []models.AuditEntry
	for rows.Next() {
		var (
			e         models.AuditEntry
			createdAt string
		)
		if err := rows.Scan(&e.ID, &e.UserID, &e.UserName, &e.Action, &e.Entity, &e.EntityID, &e.Detail, &createdAt); err != nil {
			return nil, wrap("scan audit", err)
		}
		e.CreatedAt = parseTime(createdAt)
		out = append(out, e)
	}
	return out, wrap("iterate audit", rows.Err())
}
