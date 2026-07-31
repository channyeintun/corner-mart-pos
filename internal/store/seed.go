package store

import (
	"context"
	"fmt"
	"math"
	"math/rand"
	"strings"
	"time"

	"github.com/channyeintun/pos/internal/models"
	"github.com/channyeintun/pos/internal/money"
)

// EnsureAdmin creates the first admin account if no users exist yet, so a
// fresh install is never locked out.
func (s *Store) EnsureAdmin(ctx context.Context, username, password, pin string) (bool, error) {
	n, err := s.UserCount(ctx)
	if err != nil {
		return false, err
	}
	if n > 0 {
		return false, nil
	}
	_, err = s.CreateUser(ctx, NewUser{
		Name:     "Owner",
		Username: username,
		Role:     models.RoleAdmin,
		Color:    "#6366f1",
		Password: password,
		PIN:      pin,
		IsActive: true,
	})
	if err != nil {
		return false, err
	}
	return true, nil
}

// seedProduct is one row of the starter convenience-store catalogue.
type seedProduct struct {
	name     string
	category string
	emoji    string
	barcode  string
	cost     string
	price    string
	stock    float64
	reorder  float64
	unit     string
	taxed    bool // false uses the zero-rated food tax
	age      int
	favorite bool
}

// starterCatalogue is a realistic small-format convenience assortment.
var starterCatalogue = []seedProduct{
	// Hot food & coffee
	{"Regular Coffee 12oz", "Hot Food & Coffee", "☕", "2000000000017", "0.32", "1.89", 0, 0, "ea", true, 0, true},
	{"Large Coffee 16oz", "Hot Food & Coffee", "☕", "2000000000024", "0.41", "2.29", 0, 0, "ea", true, 0, true},
	{"Cappuccino", "Hot Food & Coffee", "☕", "2000000000031", "0.55", "2.79", 0, 0, "ea", true, 0, false},
	{"Hot Dog", "Hot Food & Coffee", "🌭", "2000000000048", "0.72", "2.49", 40, 15, "ea", true, 0, true},
	{"Chicken Bao", "Hot Food & Coffee", "🥟", "2000000000055", "1.10", "3.29", 24, 10, "ea", true, 0, false},
	{"Breakfast Burrito", "Hot Food & Coffee", "🌯", "2000000000062", "1.65", "4.49", 18, 8, "ea", true, 0, false},
	{"Slurp Frozen Drink", "Hot Food & Coffee", "🥤", "2000000000079", "0.28", "1.99", 0, 0, "ea", true, 0, true},

	// Drinks
	{"Cola 500ml", "Drinks", "🥤", "5449000000996", "0.68", "1.99", 96, 36, "ea", true, 0, true},
	{"Diet Cola 500ml", "Drinks", "🥤", "5449000011527", "0.68", "1.99", 72, 36, "ea", true, 0, false},
	{"Lemon Soda 500ml", "Drinks", "🍋", "5449000131805", "0.62", "1.89", 60, 30, "ea", true, 0, false},
	{"Spring Water 600ml", "Drinks", "💧", "8801056015015", "0.24", "1.29", 144, 48, "ea", false, 0, true},
	{"Sparkling Water 500ml", "Drinks", "💦", "8801056015022", "0.34", "1.59", 48, 24, "ea", false, 0, false},
	{"Energy Drink 250ml", "Drinks", "⚡", "9002490100070", "1.05", "2.99", 84, 36, "ea", true, 0, true},
	{"Energy Drink Sugarfree", "Drinks", "⚡", "9002490218904", "1.05", "2.99", 48, 24, "ea", true, 0, false},
	{"Iced Tea Lemon 500ml", "Drinks", "🍹", "5449000054227", "0.58", "1.79", 54, 24, "ea", true, 0, false},
	{"Orange Juice 330ml", "Drinks", "🍊", "5000112637922", "0.79", "2.49", 36, 18, "ea", false, 0, false},
	{"Chocolate Milk 250ml", "Drinks", "🥛", "5000112548167", "0.55", "1.69", 30, 12, "ea", false, 0, false},
	{"Sports Drink 600ml", "Drinks", "🏃", "5060335635013", "0.85", "2.39", 42, 18, "ea", true, 0, false},

	// Snacks
	{"Potato Chips Salted 45g", "Snacks", "🍟", "5000328429502", "0.38", "1.49", 72, 30, "ea", true, 0, true},
	{"Potato Chips BBQ 45g", "Snacks", "🍟", "5000328429519", "0.38", "1.49", 66, 30, "ea", true, 0, false},
	{"Tortilla Chips 150g", "Snacks", "🌮", "5000328518329", "0.92", "2.99", 30, 12, "ea", true, 0, false},
	{"Salted Peanuts 100g", "Snacks", "🥜", "5000159461122", "0.61", "1.99", 36, 15, "ea", true, 0, false},
	{"Popcorn Sweet 90g", "Snacks", "🍿", "5000328537580", "0.48", "1.79", 28, 12, "ea", true, 0, false},
	{"Beef Jerky 50g", "Snacks", "🥩", "8801062636082", "1.85", "4.99", 24, 10, "ea", true, 0, false},
	{"Pork Rinds 60g", "Snacks", "🐖", "8801062636099", "0.74", "2.29", 20, 8, "ea", true, 0, false},

	// Confectionery
	{"Chocolate Bar Milk", "Confectionery", "🍫", "7622210449283", "0.44", "1.49", 84, 36, "ea", true, 0, true},
	{"Chocolate Bar Caramel", "Confectionery", "🍫", "5000159407236", "0.46", "1.59", 78, 36, "ea", true, 0, true},
	{"Chewing Gum Mint", "Confectionery", "🍬", "7622210592262", "0.29", "1.19", 120, 48, "ea", true, 0, true},
	{"Mints Tin", "Confectionery", "🌿", "7500435116237", "0.52", "1.89", 40, 16, "ea", true, 0, false},
	{"Gummy Bears 150g", "Confectionery", "🐻", "4001686301203", "0.72", "2.29", 36, 15, "ea", true, 0, false},
	{"Wafer Bar", "Confectionery", "🍪", "7613034626844", "0.33", "1.29", 60, 24, "ea", true, 0, false},

	// Bakery
	{"Croissant", "Bakery", "🥐", "2000000000086", "0.48", "1.79", 24, 10, "ea", false, 0, false},
	{"Blueberry Muffin", "Bakery", "🧁", "2000000000093", "0.62", "2.19", 18, 8, "ea", false, 0, false},
	{"White Sandwich Loaf", "Bakery", "🍞", "5000169005361", "0.94", "2.79", 20, 8, "ea", false, 0, false},
	{"Glazed Donut", "Bakery", "🍩", "2000000000109", "0.41", "1.59", 24, 12, "ea", false, 0, true},

	// Chilled & frozen
	{"Whole Milk 1L", "Chilled & Frozen", "🥛", "5000169000014", "0.88", "2.19", 42, 18, "ea", false, 0, true},
	{"Semi Skimmed Milk 1L", "Chilled & Frozen", "🥛", "5000169000021", "0.88", "2.19", 36, 18, "ea", false, 0, false},
	{"Large Eggs 6pk", "Chilled & Frozen", "🥚", "5010026503016", "1.34", "3.29", 24, 10, "pk", false, 0, false},
	{"Cheddar Slices 200g", "Chilled & Frozen", "🧀", "5000169158029", "1.62", "3.99", 18, 8, "ea", false, 0, false},
	{"Chicken Salad Sandwich", "Chilled & Frozen", "🥪", "2000000000116", "1.48", "4.29", 16, 8, "ea", true, 0, true},
	{"Ice Cream Tub 500ml", "Chilled & Frozen", "🍨", "8712100340512", "1.95", "5.49", 20, 8, "ea", true, 0, false},
	{"Ice Cream Bar", "Chilled & Frozen", "🍦", "8712100340529", "0.68", "2.29", 40, 16, "ea", true, 0, false},

	// Grocery
	{"Instant Noodles Cup", "Grocery", "🍜", "8801043032155", "0.42", "1.69", 60, 24, "ea", false, 0, true},
	{"Tinned Tuna 145g", "Grocery", "🐟", "5000232811207", "0.98", "2.49", 24, 10, "ea", false, 0, false},
	{"Baked Beans 400g", "Grocery", "🫘", "5000157024671", "0.61", "1.59", 30, 12, "ea", false, 0, false},
	{"Sugar 1kg", "Grocery", "🍚", "5010024000012", "0.94", "2.29", 20, 8, "kg", false, 0, false},
	{"Rice 1kg", "Grocery", "🍚", "8801043032162", "1.42", "3.49", 24, 10, "kg", false, 0, false},
	{"Cooking Oil 1L", "Grocery", "🫒", "5010024000029", "2.15", "4.99", 16, 6, "ea", false, 0, false},

	// Tobacco (age restricted)
	{"Cigarettes Regular 20s", "Tobacco", "🚬", "5000139000010", "7.10", "9.95", 40, 20, "pk", true, 21, false},
	{"Cigarettes Menthol 20s", "Tobacco", "🚬", "5000139000027", "7.10", "9.95", 30, 15, "pk", true, 21, false},
	{"Rolling Tobacco 30g", "Tobacco", "🚬", "5000139000034", "9.40", "13.49", 12, 6, "ea", true, 21, false},
	{"Disposable Lighter", "Tobacco", "🔥", "3086126700014", "0.28", "1.49", 48, 20, "ea", true, 0, false},

	// Beer & wine (age restricted)
	{"Lager 500ml Can", "Beer & Wine", "🍺", "5010134510149", "1.05", "2.79", 72, 24, "ea", true, 21, false},
	{"Lager 6-pack", "Beer & Wine", "🍻", "5010134510156", "5.90", "13.99", 18, 8, "pk", true, 21, false},
	{"Craft IPA 330ml", "Beer & Wine", "🍺", "5060083840011", "1.55", "3.99", 36, 12, "ea", true, 21, false},
	{"Cider 500ml", "Beer & Wine", "🍏", "5010134510163", "1.15", "2.99", 24, 12, "ea", true, 21, false},
	{"Red Wine 750ml", "Beer & Wine", "🍷", "3263280900010", "4.20", "9.99", 18, 6, "ea", true, 21, false},
	{"White Wine 750ml", "Beer & Wine", "🍾", "3263280900027", "4.20", "9.99", 14, 6, "ea", true, 21, false},

	// Household
	{"Toilet Roll 4pk", "Household", "🧻", "5000204512017", "1.42", "3.49", 24, 10, "pk", true, 0, false},
	{"Kitchen Towel 2pk", "Household", "🧻", "5000204512024", "1.28", "3.19", 18, 8, "pk", true, 0, false},
	{"Washing Up Liquid 500ml", "Household", "🧴", "5000204512031", "0.98", "2.59", 16, 6, "ea", true, 0, false},
	{"Bin Bags 20pk", "Household", "🗑️", "5000204512048", "1.15", "2.99", 14, 6, "pk", true, 0, false},
	{"AA Batteries 4pk", "Household", "🔋", "5000394001503", "1.85", "4.99", 20, 8, "pk", true, 0, false},

	// Health & beauty
	{"Paracetamol 16s", "Health & Beauty", "💊", "5000347014011", "0.72", "2.19", 24, 10, "pk", false, 0, false},
	{"Ibuprofen 16s", "Health & Beauty", "💊", "5000347014028", "0.85", "2.49", 20, 8, "pk", false, 0, false},
	{"Toothpaste 75ml", "Health & Beauty", "🪥", "8714789673011", "1.15", "2.99", 18, 8, "ea", true, 0, false},
	{"Hand Sanitiser 50ml", "Health & Beauty", "🧴", "8714789673028", "0.68", "1.99", 22, 10, "ea", true, 0, false},

	// Newspapers
	{"Daily Newspaper", "Newspapers", "📰", "9770307176004", "0.85", "1.20", 30, 10, "ea", false, 0, false},
	{"Weekend Magazine", "Newspapers", "📖", "9770307176011", "2.10", "3.50", 12, 5, "ea", false, 0, false},

	// Open price key for anything without a barcode
	{"Miscellaneous item", "Grocery", "🏷️", "", "0.00", "0.00", 0, 0, "ea", true, 0, false},
}

// SeedDemo fills an empty catalogue with a realistic assortment and, when
// withHistory is set, a few weeks of plausible trading so the reports have
// something to show on day one.
func (s *Store) SeedDemo(ctx context.Context, userID int64, withHistory bool) error {
	count, err := s.CountProducts(ctx, ProductFilter{IncludeInactive: true})
	if err != nil {
		return err
	}
	if count > 0 {
		return fmt.Errorf("seed: %w: the catalogue already has %d products", ErrConflict, count)
	}

	categories, err := s.Categories(ctx, true)
	if err != nil {
		return err
	}
	byName := make(map[string]int64, len(categories))
	for _, c := range categories {
		byName[c.Name] = c.ID
	}

	rates, err := s.TaxRates(ctx)
	if err != nil {
		return err
	}
	var standardTax, zeroTax int64
	for _, r := range rates {
		if r.IsDefault {
			standardTax = r.ID
		}
		if r.RateBP == 0 {
			zeroTax = r.ID
		}
	}

	suppliers := []models.Supplier{
		{Name: "Metro Wholesale", Contact: "Dana Ruiz", Phone: "555-0142", Email: "orders@metrowholesale.example", IsActive: true},
		{Name: "Fresh Daily Bakery", Contact: "Amir Haddad", Phone: "555-0188", Email: "amir@freshdaily.example", IsActive: true},
		{Name: "Coastal Beverages", Contact: "Lin Zhao", Phone: "555-0119", Email: "sales@coastalbev.example", IsActive: true},
		{Name: "Northgate Tobacco & Spirits", Contact: "Rae Okonjo", Phone: "555-0173", Email: "trade@northgate.example", IsActive: true},
	}
	supplierIDs := make([]int64, 0, len(suppliers))
	for _, sup := range suppliers {
		id, err := s.SaveSupplier(ctx, sup)
		if err != nil {
			return err
		}
		supplierIDs = append(supplierIDs, id)
	}
	supplierFor := func(category string) int64 {
		switch category {
		case "Bakery":
			return supplierIDs[1]
		case "Drinks", "Hot Food & Coffee":
			return supplierIDs[2]
		case "Tobacco", "Beer & Wine":
			return supplierIDs[3]
		default:
			return supplierIDs[0]
		}
	}

	rng := rand.New(rand.NewSource(20260731))
	productIDs := make([]int64, 0, len(starterCatalogue))

	for i, sp := range starterCatalogue {
		taxID := standardTax
		if !sp.taxed {
			taxID = zeroTax
		}
		p := models.Product{
			SKU:             fmt.Sprintf("SKU-%04d", 1001+i),
			Barcode:         sp.barcode,
			Name:            sp.name,
			CategoryID:      byName[sp.category],
			SupplierID:      supplierFor(sp.category),
			TaxRateID:       taxID,
			Unit:            sp.unit,
			Cost:            money.MustParse(sp.cost),
			Price:           money.MustParse(sp.price),
			ReorderLevel:    sp.reorder,
			ReorderQty:      sp.reorder * 2,
			TrackStock:      sp.stock > 0 || sp.reorder > 0,
			IsOpenPrice:     sp.price == "0.00",
			IsAgeRestricted: sp.age > 0,
			MinAge:          sp.age,
			IsFavorite:      sp.favorite,
			Emoji:           sp.emoji,
			IsActive:        true,
		}
		id, err := s.SaveProduct(ctx, p)
		if err != nil {
			return err
		}
		productIDs = append(productIDs, id)

		if sp.stock > 0 {
			opened := time.Now().AddDate(0, 0, -21)
			if err := s.AdjustStock(ctx, StockChange{
				ProductID: id,
				Kind:      models.MoveReceive,
				QtyDelta:  sp.stock,
				UnitCost:  p.Cost,
				RefType:   "opening",
				Note:      "Opening stock",
				UserID:    userID,
				At:        &opened,
			}); err != nil {
				return err
			}
		}
	}

	// A couple of multi-buy pack barcodes so scanning a 6-pack works.
	for i, sp := range starterCatalogue {
		if sp.name == "Lager 500ml Can" {
			_ = s.AddProductBarcode(ctx, ProductBarcode{
				ProductID: productIDs[i], Barcode: "5010134510149-6", Qty: 6, Label: "6-pack",
			})
		}
	}

	customers := []models.Customer{
		{Name: "Alex Moreno", Phone: "555-0101", Points: 340, IsActive: true},
		{Name: "Priya Nair", Phone: "555-0102", Points: 175, IsActive: true},
		{Name: "Sam Whitfield", Phone: "555-0103", Points: 62, IsActive: true},
		{Name: "Nadia Petrov", Phone: "555-0104", Points: 918, IsActive: true},
	}
	customerIDs := make([]int64, 0, len(customers))
	for _, c := range customers {
		id, err := s.SaveCustomer(ctx, c)
		if err != nil {
			return err
		}
		customerIDs = append(customerIDs, id)
	}

	if withHistory {
		if err := s.seedHistory(ctx, userID, customerIDs, rng); err != nil {
			return err
		}
	}
	return nil
}

// seedHistory writes 21 days of trading with a realistic daily shape, so
// reports, dashboards, and stock levels all look like a store that has been
// running for a while.
func (s *Store) seedHistory(ctx context.Context, userID int64, customerIDs []int64, rng *rand.Rand) error {
	methods := []string{"cash", "cash", "cash", "card", "card", "mobile"}
	now := time.Now()
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())

	for dayOffset := 20; dayOffset >= 0; dayOffset-- {
		day := today.AddDate(0, 0, -dayOffset)
		weekday := day.Weekday()

		// Deliveries land every third morning, not daily — that is how a small
		// shop actually restocks, and it leaves a realistic handful of lines
		// sitting below their reorder level by the end of the run.
		if dayOffset%3 == 0 && dayOffset > 0 {
			delivery := day.Add(6 * time.Hour)
			if err := s.seedDelivery(ctx, userID, delivery); err != nil {
				return err
			}
		}

		// Re-read the shelves after the delivery so the day only sells what is
		// actually in stock.
		stocked, err := s.Products(ctx, ProductFilter{})
		if err != nil {
			return err
		}
		var sellable []models.Product
		for _, p := range stocked {
			if p.Price > 0 && !p.IsOpenPrice && (!p.TrackStock || p.StockQty > 0) {
				sellable = append(sellable, p)
			}
		}
		if len(sellable) == 0 {
			continue
		}

		// Weekend mornings are busier; Mondays are quiet.
		volume := 34 + rng.Intn(18)
		switch weekday {
		case time.Saturday, time.Sunday:
			volume += 16
		case time.Monday:
			volume -= 8
		}
		if dayOffset == 0 {
			// Only count trade up to the current hour for today.
			elapsed := float64(now.Hour()) / 24
			volume = int(float64(volume) * math.Max(elapsed, 0.15))
		}

		for i := 0; i < volume; i++ {
			at := day.Add(saleHour(rng) + time.Duration(rng.Intn(3600))*time.Second)
			if at.After(now) {
				continue
			}
			if err := s.seedSale(ctx, userID, sellable, customerIDs, methods, at, rng); err != nil {
				return err
			}
		}

		// Perishables get written off at close. Every convenience store throws
		// away sandwiches and bakery, and the waste report should show it.
		if err := s.seedWaste(ctx, userID, sellable, day.Add(22*time.Hour), rng); err != nil {
			return err
		}
	}
	return nil
}

// seedWaste writes off a little short-life stock at the end of a trading day.
func (s *Store) seedWaste(ctx context.Context, userID int64, products []models.Product, at time.Time, rng *rand.Rand) error {
	if at.After(time.Now()) {
		return nil
	}
	perishable := map[string]bool{"Bakery": true, "Hot Food & Coffee": true, "Chilled & Frozen": true}
	for _, p := range products {
		if !perishable[p.CategoryName] || !p.TrackStock || p.StockQty < 3 {
			continue
		}
		if rng.Intn(4) != 0 {
			continue
		}
		err := s.AdjustStock(ctx, StockChange{
			ProductID: p.ID,
			Kind:      models.MoveWaste,
			QtyDelta:  -float64(1 + rng.Intn(2)),
			UnitCost:  p.Cost,
			RefType:   "manual",
			Note:      "End of day — past its date",
			UserID:    userID,
			At:        &at,
		})
		if err != nil {
			return err
		}
	}
	return nil
}

// seedDelivery tops every low product back up to its reorder quantity and
// books the movement at the given time, so the seeded ledger reads like a shop
// that gets restocked each morning.
func (s *Store) seedDelivery(ctx context.Context, userID int64, at time.Time) error {
	if at.After(time.Now()) {
		return nil
	}
	low, err := s.Products(ctx, ProductFilter{Stock: "low"})
	if err != nil {
		return err
	}
	for _, p := range low {
		target := p.ReorderQty
		if target <= 0 {
			target = p.ReorderLevel * 2
		}
		delta := math.Ceil(target - p.StockQty)
		if delta <= 0 {
			continue
		}
		err := s.AdjustStock(ctx, StockChange{
			ProductID: p.ID,
			Kind:      models.MoveReceive,
			QtyDelta:  delta,
			UnitCost:  p.Cost,
			RefType:   "delivery",
			Note:      "Morning delivery",
			UserID:    userID,
			At:        &at,
		})
		if err != nil {
			return err
		}
	}
	return nil
}

// saleHour picks a time of day weighted to the morning and evening rushes a
// convenience store actually sees.
func saleHour(rng *rand.Rand) time.Duration {
	weights := [24]int{1, 1, 1, 1, 2, 5, 12, 22, 26, 14, 10, 12, 20, 16, 11, 12, 18, 24, 22, 16, 11, 8, 5, 3}
	total := 0
	for _, w := range weights {
		total += w
	}
	pick := rng.Intn(total)
	for hour, w := range weights {
		pick -= w
		if pick < 0 {
			return time.Duration(hour) * time.Hour
		}
	}
	return 12 * time.Hour
}

// seedSale writes one historical basket directly, back-dating every timestamp.
func (s *Store) seedSale(ctx context.Context, userID int64, products []models.Product, customerIDs []int64, methods []string, at time.Time, rng *rand.Rand) error {
	lines := 1 + rng.Intn(4)
	if rng.Intn(10) == 0 {
		lines += 3
	}

	cart, err := s.CurrentCart(ctx, userID)
	if err != nil {
		return err
	}
	added := false
	seen := make(map[int64]bool, lines)
	for i := 0; i < lines; i++ {
		// Re-read the shelf: the day's earlier baskets have already moved it,
		// and the seed must never sell stock that is not there.
		p, err := s.Product(ctx, products[rng.Intn(len(products))].ID)
		if err != nil || seen[p.ID] {
			continue
		}
		if p.TrackStock && p.StockQty <= 0 {
			continue
		}
		seen[p.ID] = true
		qty := float64(1)
		if rng.Intn(5) == 0 {
			qty = float64(2 + rng.Intn(2))
		}
		if p.TrackStock && qty > p.StockQty {
			qty = p.StockQty
		}
		if err := s.AddToCart(ctx, cart.ID, p.ID, qty, nil); err != nil {
			continue
		}
		added = true
	}
	if !added {
		return nil
	}

	// Roughly one basket in six belongs to a regular, so the loyalty screen
	// has real visit and spend history behind it.
	if len(customerIDs) > 0 && rng.Intn(6) == 0 {
		if err := s.SetCartCustomer(ctx, cart.ID, customerIDs[rng.Intn(len(customerIDs))]); err != nil {
			return err
		}
	}

	current, err := s.Sale(ctx, cart.ID)
	if err != nil {
		return err
	}
	method := methods[rng.Intn(len(methods))]
	tender := current.Total
	if method == "cash" {
		// Customers hand over round money.
		tender = money.Amount(((int64(current.Total) + 499) / 500) * 500)
	}

	if _, err := s.Checkout(ctx, cart.ID, userID, 0, []Tender{{Method: method, Amount: tender}}); err != nil {
		return err
	}

	// Back-date the sale and everything hanging off it.
	ts := formatTime(at)
	if _, err := s.db.ExecContext(ctx,
		`UPDATE sales SET created_at = ?, completed_at = ? WHERE id = ?`, ts, ts, cart.ID); err != nil {
		return wrap("backdate sale", err)
	}
	if _, err := s.db.ExecContext(ctx,
		`UPDATE payments SET created_at = ? WHERE sale_id = ?`, ts, cart.ID); err != nil {
		return wrap("backdate payments", err)
	}
	if _, err := s.db.ExecContext(ctx,
		`UPDATE stock_movements SET created_at = ? WHERE ref_type = 'sale' AND ref_id = ?`, ts, cart.ID); err != nil {
		return wrap("backdate stock movements", err)
	}
	return nil
}

// SeedNeeded reports whether the catalogue is empty and worth seeding.
func (s *Store) SeedNeeded(ctx context.Context) bool {
	n, err := s.CountProducts(ctx, ProductFilter{IncludeInactive: true})
	return err == nil && n == 0
}

// SlugSKU builds a readable SKU from a product name.
func SlugSKU(name string) string {
	var b strings.Builder
	for _, r := range strings.ToUpper(name) {
		switch {
		case r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
			b.WriteRune(r)
		case r == ' ' && b.Len() > 0:
			b.WriteByte('-')
		}
		if b.Len() >= 12 {
			break
		}
	}
	return strings.Trim(b.String(), "-")
}
