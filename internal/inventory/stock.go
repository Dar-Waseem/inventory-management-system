// Package inventory holds the stock rules.
//
// It is the only code that changes a product's stock, and every change is
// saved together with a StockMovement in one database transaction. Either
// both are saved or neither is, so the history always matches the stock.
package inventory

import (
	"errors"
	"fmt"

	"inventory-management-system/internal/models"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var (
	ErrProductNotFound   = errors.New("product not found")
	ErrInvalidQuantity   = errors.New("quantity must be greater than 0")
	ErrInsufficientStock = errors.New("insufficient stock")
)

// Change describes a stock in or stock out request.
type Change struct {
	ProductID uint
	// Quantity is always positive. StockIn adds it and StockOut removes it.
	Quantity int
	Note     string
	By       Actor
}

// Actor is the user making a change, recorded in the stock history.
type Actor struct {
	UserID uint // 0 if not made by a logged-in user
	Name   string
}

func (a Actor) userID() *uint {
	if a.UserID == 0 {
		return nil
	}
	return &a.UserID
}

// CreateProduct saves a new product. If it starts with stock, an INITIAL
// movement is recorded so the history begins at the right number.
func CreateProduct(db *gorm.DB, p *models.Product, by Actor) error {
	if p.Stock < 0 {
		return ErrInvalidQuantity
	}
	return db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Omit(clause.Associations).Create(p).Error; err != nil {
			return err
		}
		if p.Stock == 0 {
			return nil
		}
		return tx.Create(&models.StockMovement{
			ProductID:   p.ID,
			Type:        models.MovementInitial,
			Quantity:    p.Stock,
			StockBefore: 0,
			StockAfter:  p.Stock,
			Note:        "initial stock",
			UserID:      by.userID(),
			PerformedBy: by.Name,
		}).Error
	})
}

// StockIn adds stock, e.g. when a purchase arrives.
func StockIn(db *gorm.DB, c Change) (models.StockMovement, error) {
	return apply(db, models.MovementIn, c)
}

// StockOut removes stock, e.g. when items are sold. It fails with
// ErrInsufficientStock rather than letting stock go below zero.
func StockOut(db *gorm.DB, c Change) (models.StockMovement, error) {
	return apply(db, models.MovementOut, c)
}

func apply(db *gorm.DB, kind models.MovementType, c Change) (models.StockMovement, error) {
	if c.Quantity <= 0 {
		return models.StockMovement{}, ErrInvalidQuantity
	}

	var movement models.StockMovement
	err := db.Transaction(func(tx *gorm.DB) error {
		// SELECT ... FOR UPDATE locks this product's row until the transaction
		// ends. If two sales arrive at the same moment, the second waits for
		// the first to finish and then sees the reduced stock. Without the
		// lock, both could read "10 in stock" and both succeed.
		var product models.Product
		err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&product, c.ProductID).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrProductNotFound
		}
		if err != nil {
			return err
		}

		delta := c.Quantity
		if kind == models.MovementOut {
			if product.Stock < c.Quantity {
				return fmt.Errorf("%w: requested %d, only %d in stock",
					ErrInsufficientStock, c.Quantity, product.Stock)
			}
			delta = -c.Quantity
		}

		before := product.Stock
		after := before + delta
		if err := tx.Model(&product).Update("stock", after).Error; err != nil {
			return err
		}
		product.Stock = after

		movement = models.StockMovement{
			ProductID:   product.ID,
			Type:        kind,
			Quantity:    delta,
			StockBefore: before,
			StockAfter:  after,
			Note:        c.Note,
			UserID:      c.By.userID(),
			PerformedBy: c.By.Name,
		}
		if err := tx.Create(&movement).Error; err != nil {
			return err
		}
		// Attach the product only after saving, so GORM doesn't try to save
		// it again as an association.
		movement.Product = &product
		return nil
	})
	return movement, err
}
