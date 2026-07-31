// Package models holds the domain types shared by the store and the templates.
package models

import (
	"fmt"
	"strings"
	"time"

	"github.com/channyeintun/pos/internal/money"
)

// Roles, ordered least to most privileged.
const (
	RoleCashier = "cashier"
	RoleManager = "manager"
	RoleAdmin   = "admin"
)

// Sale statuses.
const (
	SaleHeld          = "held"
	SaleCompleted     = "completed"
	SaleVoided        = "voided"
	SaleRefunded      = "refunded"
	SalePartialRefund = "partial_refund"
)

// Stock movement kinds.
const (
	MoveSale    = "sale"
	MoveRefund  = "refund"
	MoveReceive = "receive"
	MoveAdjust  = "adjust"
	MoveWaste   = "waste"
	MoveCount   = "count"
	MoveVoid    = "void"
)

// User is a staff member who can sign in.
type User struct {
	ID        int64
	Name      string
	Username  string
	Role      string
	Color     string
	IsActive  bool
	HasPIN    bool
	CreatedAt time.Time
}

// Initials returns up to two uppercase letters for the avatar chip.
func (u User) Initials() string {
	fields := strings.Fields(u.Name)
	switch len(fields) {
	case 0:
		return "?"
	case 1:
		if len(fields[0]) >= 2 {
			return strings.ToUpper(fields[0][:2])
		}
		return strings.ToUpper(fields[0])
	default:
		return strings.ToUpper(string(fields[0][0]) + string(fields[len(fields)-1][0]))
	}
}

// IsManager reports whether the user may perform manager-level actions.
func (u User) IsManager() bool { return u.Role == RoleManager || u.Role == RoleAdmin }

// IsAdmin reports whether the user may perform admin-only actions.
func (u User) IsAdmin() bool { return u.Role == RoleAdmin }

// RoleLabel renders the role for display.
func (u User) RoleLabel() string {
	if u.Role == "" {
		return ""
	}
	return strings.ToUpper(u.Role[:1]) + u.Role[1:]
}

// Category groups products for the register grid and reporting.
type Category struct {
	ID           int64
	Name         string
	Color        string
	Icon         string
	SortOrder    int
	IsActive     bool
	ProductCount int
}

// Supplier is a vendor products are bought from.
type Supplier struct {
	ID           int64
	Name         string
	Contact      string
	Phone        string
	Email        string
	Address      string
	Notes        string
	IsActive     bool
	CreatedAt    time.Time
	ProductCount int
}

// TaxRate is a named sales-tax percentage stored in basis points.
type TaxRate struct {
	ID        int64
	Name      string
	RateBP    int64
	IsDefault bool
}

// Percent renders the rate as a display string ("7.5").
func (t TaxRate) Percent() string { return money.FormatRate(t.RateBP) }

// Product is anything that can be sold.
type Product struct {
	ID              int64
	SKU             string
	Barcode         string
	Name            string
	CategoryID      int64
	CategoryName    string
	CategoryColor   string
	SupplierID      int64
	SupplierName    string
	TaxRateID       int64
	TaxRateBP       int64
	TaxRateName     string
	Unit            string
	Cost            money.Amount
	Price           money.Amount
	StockQty        float64
	ReorderLevel    float64
	ReorderQty      float64
	TrackStock      bool
	IsOpenPrice     bool
	IsAgeRestricted bool
	MinAge          int
	IsFavorite      bool
	Emoji           string
	// ImageHash is empty when the product has no photograph. It doubles as the
	// cache buster in the image URL, so replacing a photo changes the URL.
	ImageHash string
	IsActive  bool
	CreatedAt time.Time
	UpdatedAt time.Time
}

// Margin returns the unit gross margin.
func (p Product) Margin() money.Amount { return p.Price - p.Cost }

// MarginPct returns the gross margin as a percentage of price.
func (p Product) MarginPct() float64 {
	if p.Price == 0 {
		return 0
	}
	return float64(p.Price-p.Cost) / float64(p.Price) * 100
}

// StockValue returns stock on hand valued at cost.
func (p Product) StockValue() money.Amount { return p.Cost.Mul(p.StockQty) }

// IsLowStock reports whether stock has fallen to or below the reorder level.
func (p Product) IsLowStock() bool {
	return p.TrackStock && p.ReorderLevel > 0 && p.StockQty <= p.ReorderLevel
}

// IsOutOfStock reports whether a stock-tracked product has nothing on hand.
func (p Product) IsOutOfStock() bool { return p.TrackStock && p.StockQty <= 0 }

// StockState is a badge keyword used by the templates.
func (p Product) StockState() string {
	switch {
	case !p.TrackStock:
		return "untracked"
	case p.StockQty <= 0:
		return "out"
	case p.IsLowStock():
		return "low"
	default:
		return "ok"
	}
}

// HasImage reports whether a photograph has been uploaded for this product.
func (p Product) HasImage() bool { return p.ImageHash != "" }

// ImageURL is the address of a stored rendition. The hash is in the query
// string, so replacing a photograph changes the URL and the browser fetches the
// new one instead of serving the old one out of cache.
func (p Product) ImageURL(size string) string {
	if p.ImageHash == "" {
		return ""
	}
	if size != "full" {
		size = "thumb"
	}
	return fmt.Sprintf("/products/%d/image?size=%s&v=%s", p.ID, size, p.ImageHash)
}

// Tile returns the emoji shown on the register grid, falling back to initials.
func (p Product) Tile() string {
	if p.Emoji != "" {
		return p.Emoji
	}
	if p.Name != "" {
		return strings.ToUpper(p.Name[:1])
	}
	return "•"
}

// Customer is an optional loyalty record attached to a sale.
type Customer struct {
	ID        int64
	Name      string
	Phone     string
	Email     string
	Points    int64
	Notes     string
	IsActive  bool
	CreatedAt time.Time
	Spend     money.Amount
	Visits    int
}

// Shift is one cashier's drawer session.
type Shift struct {
	ID           int64
	UserID       int64
	UserName     string
	OpenedAt     time.Time
	ClosedAt     *time.Time
	OpeningFloat money.Amount
	CountedCash  money.Amount
	ExpectedCash money.Amount
	OverShort    money.Amount
	Status       string
	Notes        string

	// Aggregates, filled by the shift report query.
	SaleCount   int
	SalesTotal  money.Amount
	CashSales   money.Amount
	CardSales   money.Amount
	OtherSales  money.Amount
	Refunds     money.Amount
	CashIn      money.Amount
	CashOut     money.Amount
	RefundsCash money.Amount
}

// IsOpen reports whether the drawer session is still running.
func (s Shift) IsOpen() bool { return s.Status == "open" }

// Duration returns how long the shift ran (so far, if still open).
func (s Shift) Duration() time.Duration {
	end := time.Now()
	if s.ClosedAt != nil {
		end = *s.ClosedAt
	}
	return end.Sub(s.OpenedAt)
}

// CashMovement is a paid-in, paid-out, or safe-drop against a shift.
type CashMovement struct {
	ID        int64
	ShiftID   int64
	UserID    int64
	UserName  string
	Kind      string
	Amount    money.Amount
	Reason    string
	CreatedAt time.Time
}

// Sale is a basket: held, completed, voided, or refunded.
type Sale struct {
	ID          int64
	ReceiptNo   string
	ShiftID     int64
	UserID      int64
	UserName    string
	CustomerID  int64
	CustomerNam string
	Status      string
	Subtotal    money.Amount
	Discount    money.Amount
	Tax         money.Amount
	Total       money.Amount
	Cost        money.Amount
	Paid        money.Amount
	Change      money.Amount
	Refunded    money.Amount
	Note        string
	HoldLabel   string
	CreatedAt   time.Time
	CompletedAt *time.Time
	VoidedAt    *time.Time
	VoidedBy    int64
	VoidReason  string

	Items    []SaleItem
	Payments []Payment
}

// Profit returns gross profit on the sale.
func (s Sale) Profit() money.Amount { return s.Total - s.Tax - s.Cost }

// ItemCount returns the total number of units in the basket.
func (s Sale) ItemCount() float64 {
	var n float64
	for _, it := range s.Items {
		n += it.Qty
	}
	return n
}

// IsRefundable reports whether any value remains to refund.
func (s Sale) IsRefundable() bool {
	return (s.Status == SaleCompleted || s.Status == SalePartialRefund) && s.Refunded < s.Total
}

// StatusLabel renders the status for display.
func (s Sale) StatusLabel() string {
	switch s.Status {
	case SaleHeld:
		return "Held"
	case SaleCompleted:
		return "Completed"
	case SaleVoided:
		return "Voided"
	case SaleRefunded:
		return "Refunded"
	case SalePartialRefund:
		return "Part refund"
	}
	return s.Status
}

// PaymentSummary renders the payment methods used, e.g. "Cash + Card".
func (s Sale) PaymentSummary() string {
	if len(s.Payments) == 0 {
		return "—"
	}
	seen := make(map[string]bool, len(s.Payments))
	var parts []string
	for _, p := range s.Payments {
		if seen[p.Method] {
			continue
		}
		seen[p.Method] = true
		parts = append(parts, strings.ToUpper(p.Method[:1])+p.Method[1:])
	}
	return strings.Join(parts, " + ")
}

// SaleItem is one line on a sale.
type SaleItem struct {
	ID          int64
	SaleID      int64
	ProductID   int64
	Name        string
	SKU         string
	Qty         float64
	RefundedQty float64
	UnitPrice   money.Amount
	UnitCost    money.Amount
	Discount    money.Amount
	TaxRateBP   int64
	Tax         money.Amount
	Total       money.Amount
	Position    int
}

// RefundableQty returns how many units of this line can still be returned.
func (i SaleItem) RefundableQty() float64 { return i.Qty - i.RefundedQty }

// Payment is one tender against a sale.
type Payment struct {
	ID        int64
	SaleID    int64
	Method    string
	Amount    money.Amount
	Reference string
	CreatedAt time.Time
}

// PaymentMethod is a configured tender type.
type PaymentMethod struct {
	ID        int64
	Code      string
	Name      string
	IsCash    bool
	SortOrder int
	IsActive  bool
}

// Refund is a return against a completed sale.
type Refund struct {
	ID        int64
	SaleID    int64
	ReceiptNo string
	ShiftID   int64
	UserID    int64
	UserName  string
	Total     money.Amount
	Method    string
	Reason    string
	Restock   bool
	CreatedAt time.Time
	Items     []RefundItem
}

// RefundItem is one returned line.
type RefundItem struct {
	ID         int64
	RefundID   int64
	SaleItemID int64
	ProductID  int64
	Name       string
	Qty        float64
	Amount     money.Amount
}

// StockMovement is one entry in the inventory ledger.
type StockMovement struct {
	ID           int64
	ProductID    int64
	ProductName  string
	SKU          string
	Kind         string
	QtyDelta     float64
	BalanceAfter float64
	UnitCost     money.Amount
	RefType      string
	RefID        int64
	Note         string
	UserID       int64
	UserName     string
	CreatedAt    time.Time
}

// KindLabel renders the movement kind for display.
func (m StockMovement) KindLabel() string {
	switch m.Kind {
	case MoveSale:
		return "Sale"
	case MoveRefund:
		return "Refund"
	case MoveReceive:
		return "Received"
	case MoveAdjust:
		return "Adjustment"
	case MoveWaste:
		return "Waste"
	case MoveCount:
		return "Stock count"
	case MoveVoid:
		return "Void"
	}
	return m.Kind
}

// PurchaseOrder is a stock order placed with a supplier.
type PurchaseOrder struct {
	ID           int64
	PONo         string
	SupplierID   int64
	SupplierName string
	Status       string
	Total        money.Amount
	ExpectedAt   *time.Time
	Notes        string
	UserID       int64
	UserName     string
	CreatedAt    time.Time
	ReceivedAt   *time.Time
	Items        []PurchaseOrderItem
}

// StatusLabel renders the purchase order status for display.
func (p PurchaseOrder) StatusLabel() string {
	switch p.Status {
	case "draft":
		return "Draft"
	case "ordered":
		return "Ordered"
	case "partial":
		return "Part received"
	case "received":
		return "Received"
	case "cancelled":
		return "Cancelled"
	}
	return p.Status
}

// IsOpen reports whether the order can still be received against.
func (p PurchaseOrder) IsOpen() bool {
	return p.Status == "draft" || p.Status == "ordered" || p.Status == "partial"
}

// PurchaseOrderItem is one product line on a purchase order.
type PurchaseOrderItem struct {
	ID          int64
	POID        int64
	ProductID   int64
	Name        string
	SKU         string
	Unit        string
	QtyOrdered  float64
	QtyReceived float64
	UnitCost    money.Amount
}

// Outstanding returns the quantity still to be received.
func (i PurchaseOrderItem) Outstanding() float64 { return i.QtyOrdered - i.QtyReceived }

// LineTotal returns the extended cost of the ordered quantity.
func (i PurchaseOrderItem) LineTotal() money.Amount { return i.UnitCost.Mul(i.QtyOrdered) }

// AuditEntry records a notable action for accountability.
type AuditEntry struct {
	ID        int64
	UserID    int64
	UserName  string
	Action    string
	Entity    string
	EntityID  int64
	Detail    string
	CreatedAt time.Time
}
