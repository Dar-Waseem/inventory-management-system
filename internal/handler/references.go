package handler

import (
	"errors"
	"fmt"
	"net/http"

	"inventory-management-system/internal/models"

	"gorm.io/gorm"
)

var errStillUsed = errors.New("still used by products")

// deleteUnlessUsed deletes a category or supplier, unless a product still uses it.
//
// kind is "category" or "supplier" (for messages), column is the products
// column that points at it, and model is &models.Category{} or &models.Supplier{}.
func deleteUnlessUsed(w http.ResponseWriter, r *http.Request, db *gorm.DB, kind, column string, model any) {
	id, err := idParam(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	var used int64
	err = db.Transaction(func(tx *gorm.DB) error {
		// Model(&models.Product{}) only counts products that haven't been deleted.
		if err := tx.Model(&models.Product{}).Where(column+" = ?", id).Count(&used).Error; err != nil {
			return err
		}
		if used > 0 {
			return errStillUsed
		}
		// Deleted products still point at it, and the foreign key would stop
		// the delete. They no longer appear anywhere, so unlink them. Their
		// stock history is kept.
		err := tx.Unscoped().Model(&models.Product{}).Where(column+" = ?", id).UpdateColumn(column, nil).Error
		if err != nil {
			return err
		}
		res := tx.Delete(model, id)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return gorm.ErrRecordNotFound
		}
		return nil
	})

	switch {
	case errors.Is(err, errStillUsed):
		writeError(w, http.StatusConflict, fmt.Sprintf(
			"This %s is still used by %s. Move %s to another %s first, or delete %s.",
			kind, countProducts(used), them(used), kind, them(used)))
	case errors.Is(err, gorm.ErrForeignKeyViolated):
		// A product was given this category or supplier at the same moment.
		writeError(w, http.StatusConflict, fmt.Sprintf("this %s is used by a product", kind))
	case errors.Is(err, gorm.ErrRecordNotFound):
		writeError(w, http.StatusNotFound, kind+" not found")
	case err != nil:
		writeServerError(w, err)
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}

// countProducts returns "1 product" or "3 products".
func countProducts(n int64) string {
	if n == 1 {
		return "1 product"
	}
	return fmt.Sprintf("%d products", n)
}

func them(n int64) string {
	if n == 1 {
		return "it"
	}
	return "them"
}
