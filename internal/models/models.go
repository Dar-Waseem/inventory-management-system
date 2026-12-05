package models

import (
	"time"

	"gorm.io/gorm"
)

// User is someone who can log in and change the inventory.
type User struct {
	ID    uint   `gorm:"primaryKey" json:"id"`
	Name  string `gorm:"size:100;not null" json:"name"`
	Email string `gorm:"size:200;not null;uniqueIndex" json:"email"` // stored in lowercase
	// json:"-" keeps the hash out of every API response.
	PasswordHash string    `gorm:"size:100;not null" json:"-"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
}

// Category groups products, e.g. Electronics, Clothing, Furniture.
type Category struct {
	ID        uint      `gorm:"primaryKey" json:"id"`
	Name      string    `gorm:"size:100;not null;uniqueIndex" json:"name"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// Supplier is a company the shop buys products from.
type Supplier struct {
	ID        uint      `gorm:"primaryKey" json:"id"`
	Name      string    `gorm:"size:200;not null" json:"name"`
	Email     string    `gorm:"size:200" json:"email"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// Product holds product details and the current stock level.
//
// Stock is never edited directly. It only changes through the inventory
// package, which records a StockMovement for every change.
type Product struct {
	ID   uint   `gorm:"primaryKey" json:"id"`
	Name string `gorm:"size:200;not null" json:"name"`
	// SKU is unique among products that have not been deleted, so the SKU of
	// a deleted product can be reused.
	SKU string `gorm:"size:64;not null;index:idx_products_sku_active,unique,where:deleted_at IS NULL" json:"sku"`
	// Price is stored as NUMERIC(12,2) so Postgres keeps exact rupees and paise.
	Price float64 `gorm:"type:numeric(12,2);not null;default:0" json:"price"`
	// The check constraint means the database itself refuses negative stock,
	// even if a bug in the Go code tried to write it.
	Stock      int       `gorm:"not null;default:0;check:chk_products_stock_non_negative,stock >= 0" json:"stock"`
	MinStock   int       `gorm:"not null;default:0;check:chk_products_min_stock_non_negative,min_stock >= 0" json:"min_stock"`
	CategoryID *uint     `json:"category_id"`
	Category   *Category `json:"category,omitempty"`
	SupplierID *uint     `json:"supplier_id"`
	Supplier   *Supplier `json:"supplier,omitempty"`
	CreatedAt  time.Time `json:"created_at"`
	UpdatedAt  time.Time `json:"updated_at"`
	// Deleting a product only sets DeletedAt (a "soft delete"), so its stock
	// history is kept.
	DeletedAt gorm.DeletedAt `gorm:"index" json:"-"`
}

// MovementType says why stock changed.
type MovementType string

const (
	MovementInitial MovementType = "INITIAL" // stock the product was created with
	MovementIn      MovementType = "IN"      // goods arrived, e.g. a purchase
	MovementOut     MovementType = "OUT"     // goods left, e.g. a sale
)

// StockMovement is one line in the stock history. Rows are only ever
// inserted, never updated or deleted, so the history can always explain how
// a product reached its current stock.
type StockMovement struct {
	ID        uint         `gorm:"primaryKey" json:"id"`
	ProductID uint         `gorm:"not null;index" json:"product_id"`
	Product   *Product     `json:"product,omitempty"`
	Type      MovementType `gorm:"size:16;not null;index" json:"type"`
	// Quantity is signed: positive when stock comes in, negative when it goes out.
	Quantity    int    `gorm:"not null" json:"quantity"`
	StockBefore int    `gorm:"not null" json:"stock_before"`
	StockAfter  int    `gorm:"not null" json:"stock_after"`
	Note        string `gorm:"size:500" json:"note"`
	// UserID is the logged-in user who made the change. PerformedBy keeps
	// their name as it was at the time.
	UserID      *uint     `gorm:"index" json:"user_id"`
	User        *User     `json:"-"`
	PerformedBy string    `gorm:"size:100" json:"performed_by"`
	CreatedAt   time.Time `gorm:"index" json:"created_at"`
}
