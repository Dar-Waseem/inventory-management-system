package inventory_test

import (
	"errors"
	"sync"
	"testing"

	"inventory-management-system/internal/inventory"
	"inventory-management-system/internal/models"
	"inventory-management-system/internal/testdb"

	"gorm.io/gorm"
)

func newProduct(t *testing.T, db *gorm.DB, name, sku string, price float64, stock, minStock int) models.Product {
	t.Helper()
	p := models.Product{Name: name, SKU: sku, Price: price, Stock: stock, MinStock: minStock}
	if err := inventory.CreateProduct(db, &p, inventory.Actor{Name: "tester"}); err != nil {
		t.Fatalf("create %s: %v", name, err)
	}
	return p
}

func stockOf(t *testing.T, db *gorm.DB, id uint) int {
	t.Helper()
	var p models.Product
	if err := db.First(&p, id).Error; err != nil {
		t.Fatalf("load product %d: %v", id, err)
	}
	return p.Stock
}

// Scenarios 1, 2, 3 and 5 from the spec: create with 20, buy 30, sell 5,
// sell 10, then check the history explains every step.
func TestStockInOutAndHistory(t *testing.T) {
	db := testdb.Open(t, "test_inventory")
	kb := newProduct(t, db, "Keyboard", "KB-001", 1000, 20, 0)

	steps := []struct {
		fn   func(*gorm.DB, inventory.Change) (models.StockMovement, error)
		qty  int
		want int
	}{
		{inventory.StockIn, 30, 50},
		{inventory.StockOut, 5, 45},
		{inventory.StockOut, 10, 35},
	}
	for _, s := range steps {
		m, err := s.fn(db, inventory.Change{ProductID: kb.ID, Quantity: s.qty, By: inventory.Actor{Name: "asha"}})
		if err != nil {
			t.Fatalf("change by %d: %v", s.qty, err)
		}
		if m.StockAfter != s.want {
			t.Fatalf("stock after = %d, want %d", m.StockAfter, s.want)
		}
	}
	if got := stockOf(t, db, kb.ID); got != 35 {
		t.Fatalf("stock = %d, want 35", got)
	}

	history, total, err := inventory.History(db, inventory.HistoryFilter{ProductID: kb.ID, Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if total != 4 {
		t.Fatalf("history has %d entries, want 4", total)
	}
	// Newest first.
	want := []struct {
		kind               models.MovementType
		qty, before, after int
	}{
		{models.MovementOut, -10, 45, 35},
		{models.MovementOut, -5, 50, 45},
		{models.MovementIn, 30, 20, 50},
		{models.MovementInitial, 20, 0, 20},
	}
	for i, w := range want {
		m := history[i]
		if m.Type != w.kind || m.Quantity != w.qty || m.StockBefore != w.before || m.StockAfter != w.after {
			t.Errorf("history[%d] = %s %+d (%d→%d), want %s %+d (%d→%d)",
				i, m.Type, m.Quantity, m.StockBefore, m.StockAfter, w.kind, w.qty, w.before, w.after)
		}
	}
	if history[0].PerformedBy != "asha" {
		t.Errorf("performed_by = %q, want asha", history[0].PerformedBy)
	}
}

func TestStockOutNeverGoesNegative(t *testing.T) {
	db := testdb.Open(t, "test_inventory")
	monitor := newProduct(t, db, "Monitor", "MON-001", 12000, 3, 0)

	_, err := inventory.StockOut(db, inventory.Change{ProductID: monitor.ID, Quantity: 5})
	if !errors.Is(err, inventory.ErrInsufficientStock) {
		t.Fatalf("err = %v, want ErrInsufficientStock", err)
	}
	if got := stockOf(t, db, monitor.ID); got != 3 {
		t.Fatalf("stock = %d, want unchanged 3", got)
	}
	_, total, _ := inventory.History(db, inventory.HistoryFilter{ProductID: monitor.ID, Type: models.MovementOut, Limit: 10})
	if total != 0 {
		t.Fatalf("a failed sale was recorded in the history")
	}

	// Selling exactly what's left is fine.
	if _, err := inventory.StockOut(db, inventory.Change{ProductID: monitor.ID, Quantity: 3}); err != nil {
		t.Fatalf("selling the last 3: %v", err)
	}
	if got := stockOf(t, db, monitor.ID); got != 0 {
		t.Fatalf("stock = %d, want 0", got)
	}
}

func TestDatabaseRejectsNegativeStock(t *testing.T) {
	db := testdb.Open(t, "test_inventory")
	mouse := newProduct(t, db, "Mouse", "MOU-001", 500, 5, 10)

	// Bypass the inventory package on purpose: the check constraint must stop it.
	err := db.Model(&models.Product{}).Where("id = ?", mouse.ID).Update("stock", -1).Error
	if !errors.Is(err, gorm.ErrCheckConstraintViolated) {
		t.Fatalf("err = %v, want ErrCheckConstraintViolated", err)
	}
}

// 25 customers each try to buy 1 of the last 10 at the same moment. Exactly
// 10 must succeed, and stock must end at 0, not below.
func TestConcurrentSalesDoNotOversell(t *testing.T) {
	db := testdb.Open(t, "test_inventory")
	laptop := newProduct(t, db, "Laptop", "LAP-001", 50000, 10, 0)

	const buyers = 25
	var wg sync.WaitGroup
	results := make(chan error, buyers)
	for range buyers {
		wg.Go(func() {
			_, err := inventory.StockOut(db, inventory.Change{ProductID: laptop.ID, Quantity: 1})
			results <- err
		})
	}
	wg.Wait()
	close(results)

	sold, refused := 0, 0
	for err := range results {
		switch {
		case err == nil:
			sold++
		case errors.Is(err, inventory.ErrInsufficientStock):
			refused++
		default:
			t.Errorf("unexpected error: %v", err)
		}
	}
	if sold != 10 || refused != 15 {
		t.Fatalf("sold %d, refused %d; want 10 and 15", sold, refused)
	}
	if got := stockOf(t, db, laptop.ID); got != 0 {
		t.Fatalf("stock = %d, want 0", got)
	}
	_, outs, _ := inventory.History(db, inventory.HistoryFilter{ProductID: laptop.ID, Type: models.MovementOut, Limit: 100})
	if outs != 10 {
		t.Fatalf("history has %d sales, want 10", outs)
	}
}

func TestInvalidChanges(t *testing.T) {
	db := testdb.Open(t, "test_inventory")
	kb := newProduct(t, db, "Keyboard", "KB-001", 1000, 5, 0)

	for _, qty := range []int{0, -3} {
		if _, err := inventory.StockIn(db, inventory.Change{ProductID: kb.ID, Quantity: qty}); !errors.Is(err, inventory.ErrInvalidQuantity) {
			t.Errorf("StockIn(%d): err = %v, want ErrInvalidQuantity", qty, err)
		}
	}
	if _, err := inventory.StockIn(db, inventory.Change{ProductID: 9999, Quantity: 1}); !errors.Is(err, inventory.ErrProductNotFound) {
		t.Errorf("unknown product: err = %v, want ErrProductNotFound", err)
	}

	// A deleted product can't receive or lose stock.
	if err := db.Delete(&kb).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := inventory.StockIn(db, inventory.Change{ProductID: kb.ID, Quantity: 1}); !errors.Is(err, inventory.ErrProductNotFound) {
		t.Errorf("deleted product: err = %v, want ErrProductNotFound", err)
	}
}

// Scenario 4 from the spec, plus the edge cases around the minimum.
func TestLowStock(t *testing.T) {
	db := testdb.Open(t, "test_inventory")
	newProduct(t, db, "Keyboard", "KB-001", 1000, 25, 5) // fine
	newProduct(t, db, "Mouse", "MOU-001", 500, 5, 10)    // low by 5
	newProduct(t, db, "Monitor", "MON-001", 12000, 3, 5) // low by 2
	newProduct(t, db, "Cable", "CAB-001", 100, 10, 10)   // exactly at minimum: not low
	newProduct(t, db, "Sticker", "STK-001", 10, 0, 0)    // no minimum set: never low
	deleted := newProduct(t, db, "Old", "OLD-001", 1, 0, 50)
	db.Delete(&deleted)

	items, err := inventory.LowStock(db)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 2 {
		t.Fatalf("got %d low-stock items, want 2: %+v", len(items), items)
	}
	if items[0].Name != "Mouse" || items[0].RestockNeeded != 5 {
		t.Errorf("first = %+v, want Mouse needing 5", items[0])
	}
	if items[1].Name != "Monitor" || items[1].RestockNeeded != 2 {
		t.Errorf("second = %+v, want Monitor needing 2", items[1])
	}
}

func TestSummary(t *testing.T) {
	db := testdb.Open(t, "test_inventory")
	newProduct(t, db, "Laptop", "LAP-001", 50000, 10, 0)
	kb := newProduct(t, db, "Keyboard", "KB-001", 1000, 25, 5)
	newProduct(t, db, "Mouse", "MOU-001", 500, 5, 10)
	newProduct(t, db, "Monitor", "MON-001", 12000, 3, 5)

	if _, err := inventory.StockOut(db, inventory.Change{ProductID: kb.ID, Quantity: 4}); err != nil {
		t.Fatal(err)
	}

	s, err := inventory.GetSummary(db)
	if err != nil {
		t.Fatal(err)
	}
	// 50000×10 + 1000×21 + 500×5 + 12000×3
	want := inventory.Summary{
		TotalProducts:    4,
		TotalUnits:       39,
		TotalValue:       559500,
		LowStockProducts: 2,
		UnitsIn:          43,
		UnitsOut:         4,
	}
	if s != want {
		t.Fatalf("summary = %+v\nwant      %+v", s, want)
	}
}
