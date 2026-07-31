package store

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/channyeintun/pos/internal/models"
	"github.com/channyeintun/pos/internal/money"
)

// Customers lists loyalty members, optionally filtered by a search term.
func (s *Store) Customers(ctx context.Context, search string, limit int) ([]models.Customer, error) {
	var (
		where string
		args  []any
	)
	if q := strings.TrimSpace(search); q != "" {
		like := "%" + strings.ToLower(q) + "%"
		where = ` WHERE LOWER(c.name) LIKE ? OR c.phone LIKE ? OR LOWER(c.email) LIKE ?`
		args = append(args, like, "%"+q+"%", like)
	}
	if limit <= 0 {
		limit = 100
	}

	rows, err := s.db.QueryContext(ctx, `
		SELECT c.id, c.name, c.phone, c.email, c.points, c.notes, c.is_active, c.created_at,
		       COALESCE((SELECT SUM(total_cents) FROM sales sa
		                 WHERE sa.customer_id = c.id AND sa.status IN ('completed', 'partial_refund')), 0),
		       COALESCE((SELECT COUNT(*) FROM sales sa
		                 WHERE sa.customer_id = c.id AND sa.status IN ('completed', 'partial_refund', 'refunded')), 0)
		FROM customers c`+where+`
		ORDER BY c.name LIMIT `+strconv.Itoa(limit), args...)
	if err != nil {
		return nil, wrap("list customers", err)
	}
	defer rows.Close()

	var out []models.Customer
	for rows.Next() {
		var (
			c         models.Customer
			active    int
			createdAt string
			spend     int64
		)
		if err := rows.Scan(&c.ID, &c.Name, &c.Phone, &c.Email, &c.Points, &c.Notes,
			&active, &createdAt, &spend, &c.Visits); err != nil {
			return nil, wrap("scan customer", err)
		}
		c.IsActive = active == 1
		c.CreatedAt = parseTime(createdAt)
		c.Spend = money.Amount(spend)
		out = append(out, c)
	}
	return out, wrap("iterate customers", rows.Err())
}

// Customer loads one loyalty member.
func (s *Store) Customer(ctx context.Context, id int64) (models.Customer, error) {
	var (
		c         models.Customer
		active    int
		createdAt string
	)
	err := s.db.QueryRowContext(ctx,
		`SELECT id, name, phone, email, points, notes, is_active, created_at FROM customers WHERE id = ?`, id).
		Scan(&c.ID, &c.Name, &c.Phone, &c.Email, &c.Points, &c.Notes, &active, &createdAt)
	c.IsActive = active == 1
	c.CreatedAt = parseTime(createdAt)
	return c, wrap("load customer", err)
}

// SaveCustomer inserts or updates a loyalty member and returns its ID.
func (s *Store) SaveCustomer(ctx context.Context, c models.Customer) (int64, error) {
	if strings.TrimSpace(c.Name) == "" {
		return 0, fmt.Errorf("save customer: %w: name is required", ErrConflict)
	}
	if c.ID == 0 {
		res, err := s.db.ExecContext(ctx, `
			INSERT INTO customers (name, phone, email, points, notes, is_active, created_at)
			VALUES (?, ?, ?, ?, ?, ?, ?)`,
			strings.TrimSpace(c.Name), c.Phone, c.Email, c.Points, c.Notes, boolInt(c.IsActive), nowString())
		if err != nil {
			return 0, wrap("create customer", err)
		}
		id, _ := res.LastInsertId()
		return id, nil
	}
	_, err := s.db.ExecContext(ctx,
		`UPDATE customers SET name = ?, phone = ?, email = ?, notes = ?, is_active = ? WHERE id = ?`,
		strings.TrimSpace(c.Name), c.Phone, c.Email, c.Notes, boolInt(c.IsActive), c.ID)
	return c.ID, wrap("update customer", err)
}

// DeleteCustomer removes a loyalty member; their sales keep their history.
func (s *Store) DeleteCustomer(ctx context.Context, id int64) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM customers WHERE id = ?`, id)
	return wrap("delete customer", err)
}

// AdjustPoints adds to or removes from a member's loyalty balance.
func (s *Store) AdjustPoints(ctx context.Context, id int64, delta int64) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE customers SET points = MAX(0, points + ?) WHERE id = ?`, delta, id)
	return wrap("adjust points", err)
}

// --- payment methods --------------------------------------------------------

// PaymentMethods lists configured tender types.
func (s *Store) PaymentMethods(ctx context.Context, includeInactive bool) ([]models.PaymentMethod, error) {
	q := `SELECT id, code, name, is_cash, sort_order, is_active FROM payment_methods`
	if !includeInactive {
		q += ` WHERE is_active = 1`
	}
	q += ` ORDER BY sort_order, name`

	rows, err := s.db.QueryContext(ctx, q)
	if err != nil {
		return nil, wrap("list payment methods", err)
	}
	defer rows.Close()

	var out []models.PaymentMethod
	for rows.Next() {
		var (
			m            models.PaymentMethod
			cash, active int
		)
		if err := rows.Scan(&m.ID, &m.Code, &m.Name, &cash, &m.SortOrder, &active); err != nil {
			return nil, wrap("scan payment method", err)
		}
		m.IsCash = cash == 1
		m.IsActive = active == 1
		out = append(out, m)
	}
	return out, wrap("iterate payment methods", rows.Err())
}

// SavePaymentMethod inserts or updates a tender type.
func (s *Store) SavePaymentMethod(ctx context.Context, m models.PaymentMethod) (int64, error) {
	code := strings.ToLower(strings.TrimSpace(m.Code))
	if code == "" || strings.TrimSpace(m.Name) == "" {
		return 0, fmt.Errorf("save payment method: %w: code and name are required", ErrConflict)
	}
	if m.ID == 0 {
		res, err := s.db.ExecContext(ctx,
			`INSERT INTO payment_methods (code, name, is_cash, sort_order, is_active) VALUES (?, ?, ?, ?, ?)`,
			code, strings.TrimSpace(m.Name), boolInt(m.IsCash), m.SortOrder, boolInt(m.IsActive))
		if err != nil {
			return 0, wrap("create payment method", err)
		}
		id, _ := res.LastInsertId()
		return id, nil
	}
	_, err := s.db.ExecContext(ctx,
		`UPDATE payment_methods SET name = ?, is_cash = ?, sort_order = ?, is_active = ? WHERE id = ?`,
		strings.TrimSpace(m.Name), boolInt(m.IsCash), m.SortOrder, boolInt(m.IsActive), m.ID)
	return m.ID, wrap("update payment method", err)
}

// DeletePaymentMethod removes a tender type that is not in use.
func (s *Store) DeletePaymentMethod(ctx context.Context, id int64) error {
	var code string
	if err := s.db.QueryRowContext(ctx, `SELECT code FROM payment_methods WHERE id = ?`, id).Scan(&code); err != nil {
		return wrap("load payment method", err)
	}
	if code == "cash" {
		return fmt.Errorf("delete payment method: %w: cash cannot be removed", ErrConflict)
	}
	var used int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM payments WHERE method = ?`, code).Scan(&used); err != nil {
		return wrap("check payment method usage", err)
	}
	if used > 0 {
		return fmt.Errorf("delete payment method: %w: %d payments use it, deactivate it instead", ErrConflict, used)
	}
	_, err := s.db.ExecContext(ctx, `DELETE FROM payment_methods WHERE id = ?`, id)
	return wrap("delete payment method", err)
}
