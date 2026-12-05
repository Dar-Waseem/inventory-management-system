package inventory

import (
	"time"

	"inventory-management-system/internal/models"

	"gorm.io/gorm"
)

// LowStockItem is a product whose stock is below its minimum.
type LowStockItem struct {
	ID       uint   `json:"id"`
	Name     string `json:"name"`
	SKU      string `json:"sku"`
	Stock    int    `json:"stock"`
	MinStock int    `json:"min_stock"`
	// RestockNeeded is how many units to buy to get back to the minimum.
	RestockNeeded int `json:"restock_needed"`
}

// LowStock lists products with stock below their minimum, most urgent first.
// A product whose minimum is 0 is never low.
func LowStock(db *gorm.DB) ([]LowStockItem, error) {
	items := []LowStockItem{}
	err := db.Model(&models.Product{}).
		Select("id, name, sku, stock, min_stock, min_stock - stock AS restock_needed").
		Where("stock < min_stock").
		Order("restock_needed DESC, name").
		Scan(&items).Error
	return items, err
}

// HistoryFilter narrows the stock history. Zero values mean "no filter".
type HistoryFilter struct {
	ProductID uint
	Type      models.MovementType
	From      time.Time // inclusive
	To        time.Time // exclusive
	Limit     int       // 0 means no limit
	Offset    int
}

// History returns stock movements, newest first, plus the total number of
// movements that match the filter (for paging).
func History(db *gorm.DB, f HistoryFilter) ([]models.StockMovement, int64, error) {
	filtered := func() *gorm.DB {
		q := db.Model(&models.StockMovement{})
		if f.ProductID != 0 {
			q = q.Where("product_id = ?", f.ProductID)
		}
		if f.Type != "" {
			q = q.Where("type = ?", f.Type)
		}
		if !f.From.IsZero() {
			q = q.Where("created_at >= ?", f.From)
		}
		if !f.To.IsZero() {
			q = q.Where("created_at < ?", f.To)
		}
		return q
	}

	var total int64
	if err := filtered().Count(&total).Error; err != nil {
		return nil, 0, err
	}

	q := filtered().
		// Unscoped so movements of deleted products still show the product.
		Preload("Product", func(tx *gorm.DB) *gorm.DB { return tx.Unscoped() }).
		Order("created_at DESC, id DESC")
	if f.Limit > 0 {
		q = q.Limit(f.Limit).Offset(f.Offset)
	}
	movements := []models.StockMovement{}
	err := q.Find(&movements).Error
	return movements, total, err
}

// Summary answers "what do we have and what is it worth?".
type Summary struct {
	TotalProducts    int64   `json:"total_products"`
	TotalUnits       int64   `json:"total_units"`
	TotalValue       float64 `json:"total_value"` // sum of price × stock
	LowStockProducts int64   `json:"low_stock_products"`
	UnitsIn          int64   `json:"units_in"`  // all units ever received, including initial stock
	UnitsOut         int64   `json:"units_out"` // all units ever removed (sold)
}

// GetSummary calculates the inventory summary in the database.
func GetSummary(db *gorm.DB) (Summary, error) {
	var s Summary
	err := db.Raw(`
		SELECT COUNT(*)                                 AS total_products,
		       COALESCE(SUM(stock), 0)                  AS total_units,
		       COALESCE(SUM(price * stock), 0)          AS total_value,
		       COUNT(*) FILTER (WHERE stock < min_stock) AS low_stock_products
		FROM products
		WHERE deleted_at IS NULL`).Scan(&s).Error
	if err != nil {
		return s, err
	}

	var moved struct {
		UnitsIn  int64
		UnitsOut int64
	}
	err = db.Raw(`
		SELECT COALESCE(SUM(quantity) FILTER (WHERE quantity > 0), 0)  AS units_in,
		       COALESCE(-SUM(quantity) FILTER (WHERE quantity < 0), 0) AS units_out
		FROM stock_movements`).Scan(&moved).Error
	s.UnitsIn, s.UnitsOut = moved.UnitsIn, moved.UnitsOut
	return s, err
}
