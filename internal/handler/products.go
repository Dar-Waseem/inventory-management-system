package handler

import (
	"errors"
	"fmt"
	"net/http"
	"strings"

	"inventory-management-system/internal/inventory"
	"inventory-management-system/internal/models"

	"github.com/jackc/pgx/v5/pgconn"
	"gorm.io/gorm"
)

// maxPrice is the largest value a NUMERIC(12,2) column can hold.
const maxPrice = 9_999_999_999.99

type ProductHandler struct {
	DB *gorm.DB
}

type createProductRequest struct {
	Name       string   `json:"name"`
	SKU        string   `json:"sku"`
	Price      *float64 `json:"price"` // pointer so we can tell "missing" from 0
	Stock      int      `json:"stock"`
	MinStock   int      `json:"min_stock"`
	CategoryID *uint    `json:"category_id"`
	SupplierID *uint    `json:"supplier_id"`
}

// updateProductRequest uses pointers so fields left out of the body stay unchanged.
type updateProductRequest struct {
	Name       *string  `json:"name"`
	SKU        *string  `json:"sku"`
	Price      *float64 `json:"price"`
	MinStock   *int     `json:"min_stock"`
	CategoryID *uint    `json:"category_id"`
	SupplierID *uint    `json:"supplier_id"`
	// Stock is only here so we can explain why it can't be changed.
	Stock *int `json:"stock"`
}

// GET /products?q=keyboard&category_id=1&page=1&limit=20
func (h ProductHandler) List(w http.ResponseWriter, r *http.Request) {
	pg, err := pagingParams(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	search := strings.TrimSpace(r.URL.Query().Get("q"))
	var categoryID uint
	if s := r.URL.Query().Get("category_id"); s != "" {
		if categoryID, err = parseID(s); err != nil {
			writeError(w, http.StatusBadRequest, "invalid category_id")
			return
		}
	}

	filtered := func() *gorm.DB {
		q := h.DB.Model(&models.Product{})
		if search != "" {
			like := "%" + likeEscaper.Replace(search) + "%"
			q = q.Where("(name ILIKE ? OR sku ILIKE ?)", like, like)
		}
		if categoryID != 0 {
			q = q.Where("category_id = ?", categoryID)
		}
		return q
	}

	var total int64
	if err := filtered().Count(&total).Error; err != nil {
		writeServerError(w, err)
		return
	}
	products := []models.Product{}
	err = filtered().
		Preload("Category").
		Preload("Supplier").
		Order("name, id").
		Limit(pg.Limit).
		Offset(pg.offset()).
		Find(&products).Error
	if err != nil {
		writeServerError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, listResponse{Data: products, Total: total, Page: pg.Page, Limit: pg.Limit})
}

// GET /products/{id}
func (h ProductHandler) Get(w http.ResponseWriter, r *http.Request) {
	id, err := idParam(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	h.respondWithProduct(w, http.StatusOK, id)
}

// POST /products
func (h ProductHandler) Create(w http.ResponseWriter, r *http.Request) {
	var req createProductRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	req.SKU = strings.TrimSpace(req.SKU)

	if req.Price == nil {
		writeError(w, http.StatusBadRequest, "price is required")
		return
	}
	if msg := validateProduct(req.Name, req.SKU, *req.Price, req.MinStock); msg != "" {
		writeError(w, http.StatusBadRequest, msg)
		return
	}
	if req.Stock < 0 {
		writeError(w, http.StatusBadRequest, "stock cannot be negative")
		return
	}

	product := models.Product{
		Name:       req.Name,
		SKU:        req.SKU,
		Price:      *req.Price,
		Stock:      req.Stock,
		MinStock:   req.MinStock,
		CategoryID: nilIfZero(req.CategoryID),
		SupplierID: nilIfZero(req.SupplierID),
	}
	if err := inventory.CreateProduct(h.DB, &product, actor(r)); err != nil {
		writeProductSaveError(w, err, product.SKU)
		return
	}
	h.respondWithProduct(w, http.StatusCreated, product.ID)
}

// PUT /products/{id}
func (h ProductHandler) Update(w http.ResponseWriter, r *http.Request) {
	id, err := idParam(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	var req updateProductRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if req.Stock != nil {
		writeError(w, http.StatusBadRequest,
			"stock cannot be changed here; use POST /stock/in or POST /stock/out so the change is recorded in the history")
		return
	}

	var product models.Product
	err = h.DB.First(&product, id).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		writeError(w, http.StatusNotFound, "product not found")
		return
	}
	if err != nil {
		writeServerError(w, err)
		return
	}

	if req.Name != nil {
		product.Name = strings.TrimSpace(*req.Name)
	}
	if req.SKU != nil {
		product.SKU = strings.TrimSpace(*req.SKU)
	}
	if req.Price != nil {
		product.Price = *req.Price
	}
	if req.MinStock != nil {
		product.MinStock = *req.MinStock
	}
	// 0 means "remove": {"category_id": 0} takes the product out of its category.
	if req.CategoryID != nil {
		product.CategoryID = nilIfZero(req.CategoryID)
	}
	if req.SupplierID != nil {
		product.SupplierID = nilIfZero(req.SupplierID)
	}
	if msg := validateProduct(product.Name, product.SKU, product.Price, product.MinStock); msg != "" {
		writeError(w, http.StatusBadRequest, msg)
		return
	}

	// Select lists exactly which columns to write. Stock is deliberately left
	// out: writing back the stock we read a moment ago could undo a sale that
	// happened in between.
	err = h.DB.Model(&product).
		Select("name", "sku", "price", "min_stock", "category_id", "supplier_id").
		Updates(&product).Error
	if err != nil {
		writeProductSaveError(w, err, product.SKU)
		return
	}
	h.respondWithProduct(w, http.StatusOK, product.ID)
}

// DELETE /products/{id}
//
// This is a soft delete: the product disappears from the API but its stock
// history is kept, and its SKU can be used for a new product.
func (h ProductHandler) Delete(w http.ResponseWriter, r *http.Request) {
	id, err := idParam(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	res := h.DB.Delete(&models.Product{}, id)
	if res.Error != nil {
		writeServerError(w, res.Error)
		return
	}
	if res.RowsAffected == 0 {
		writeError(w, http.StatusNotFound, "product not found")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// respondWithProduct loads a product with its category and supplier and sends it.
func (h ProductHandler) respondWithProduct(w http.ResponseWriter, status int, id uint) {
	var product models.Product
	err := h.DB.Preload("Category").Preload("Supplier").First(&product, id).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		writeError(w, http.StatusNotFound, "product not found")
		return
	}
	if err != nil {
		writeServerError(w, err)
		return
	}
	writeJSON(w, status, product)
}

func validateProduct(name, sku string, price float64, minStock int) string {
	switch {
	case name == "":
		return "name is required"
	case len(name) > 200:
		return "name must be at most 200 characters"
	case sku == "":
		return "sku is required"
	case len(sku) > 64:
		return "sku must be at most 64 characters"
	case price < 0:
		return "price cannot be negative"
	case price > maxPrice:
		return "price is too large"
	case minStock < 0:
		return "min_stock cannot be negative"
	}
	return ""
}

// writeProductSaveError turns database errors from saving a product into
// helpful responses.
func writeProductSaveError(w http.ResponseWriter, err error, sku string) {
	switch {
	case errors.Is(err, gorm.ErrDuplicatedKey):
		writeError(w, http.StatusConflict, fmt.Sprintf("a product with SKU %q already exists", sku))
	case errors.Is(err, gorm.ErrForeignKeyViolated):
		writeError(w, http.StatusBadRequest, missingReference(err))
	default:
		writeServerError(w, err)
	}
}

// missingReference names the field whose ID doesn't exist, using the name of
// the foreign key constraint that Postgres reports.
func missingReference(err error) string {
	if pgErr, ok := errors.AsType[*pgconn.PgError](err); ok {
		switch pgErr.ConstraintName {
		case "fk_products_category":
			return "category_id does not match any category"
		case "fk_products_supplier":
			return "supplier_id does not match any supplier"
		}
	}
	return "category_id or supplier_id does not match an existing record"
}

// nilIfZero treats an ID of 0 as "no category" or "no supplier".
func nilIfZero(id *uint) *uint {
	if id == nil || *id == 0 {
		return nil
	}
	return id
}

// likeEscaper stops % and _ in a search term from acting as wildcards.
var likeEscaper = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
