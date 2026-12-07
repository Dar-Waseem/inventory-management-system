package handler

import (
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"

	"inventory-management-system/internal/bills"
	"inventory-management-system/internal/inventory"
	"inventory-management-system/internal/models"

	"gorm.io/gorm"
)

const maxBillSize = 10 << 20 // 10 MB

type BillHandler struct {
	DB     *gorm.DB
	Reader bills.Reader // nil when no AI key is set
}

// scannedItem is a bill line plus the existing product it seems to be.
type scannedItem struct {
	bills.Item
	ProductID   *uint  `json:"product_id"`   // nil: looks like a new product
	ProductName string `json:"product_name"` // name of the matched product
}

type scanResponse struct {
	Supplier   string        `json:"supplier"`
	SupplierID *uint         `json:"supplier_id"` // matched by name
	Items      []scannedItem `json:"items"`
}

// POST /bills/scan  (multipart form, field "file": an image or PDF)
//
// Reads the bill and returns its items matched to existing products.
// Nothing is saved: the user reviews the items, then calls /bills/import.
func (h BillHandler) Scan(w http.ResponseWriter, r *http.Request) {
	if h.Reader == nil {
		writeError(w, http.StatusServiceUnavailable, "bill scanning is not set up: set GEMINI_API_KEY (free) or ANTHROPIC_API_KEY on the server")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxBillSize+1<<20)
	file, header, err := r.FormFile("file")
	if err != nil {
		writeError(w, http.StatusBadRequest, "send the bill as a file in the form field \"file\" (at most 10 MB)")
		return
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, maxBillSize+1))
	if err != nil {
		writeError(w, http.StatusBadRequest, "could not read the file")
		return
	}
	if len(data) > maxBillSize {
		writeError(w, http.StatusRequestEntityTooLarge, "the file is larger than 10 MB")
		return
	}
	// Trust the bytes, not the browser's label.
	mediaType := http.DetectContentType(data)
	if i := strings.IndexByte(mediaType, ';'); i >= 0 {
		mediaType = mediaType[:i]
	}
	if !bills.SupportedTypes[mediaType] {
		writeError(w, http.StatusUnsupportedMediaType,
			fmt.Sprintf("%s is a %s file; upload a JPEG, PNG, WebP, GIF or PDF", header.Filename, mediaType))
		return
	}

	bill, err := h.Reader.Read(r.Context(), data, mediaType)
	if errors.Is(err, bills.ErrNotABill) {
		writeError(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	if err != nil {
		log.Printf("bill scan: %v", err)
		writeError(w, http.StatusBadGateway, "could not read the bill right now, please try again")
		return
	}

	resp := scanResponse{Supplier: bill.Supplier, Items: make([]scannedItem, 0, len(bill.Items))}
	if bill.Supplier != "" {
		var s models.Supplier
		if h.DB.Where("LOWER(name) = LOWER(?)", strings.TrimSpace(bill.Supplier)).Limit(1).Find(&s).Error == nil && s.ID != 0 {
			resp.SupplierID = &s.ID
		}
	}
	for _, it := range bill.Items {
		item := scannedItem{Item: it}
		if p, ok := h.match(it); ok {
			item.ProductID = &p.ID
			item.ProductName = p.Name
		}
		resp.Items = append(resp.Items, item)
	}
	writeJSON(w, http.StatusOK, resp)
}

// match finds the product a bill line refers to: same SKU first, then same name.
func (h BillHandler) match(it bills.Item) (models.Product, bool) {
	var p models.Product
	if sku := strings.TrimSpace(it.SKU); sku != "" {
		if h.DB.Where("LOWER(sku) = LOWER(?)", sku).Limit(1).Find(&p).Error == nil && p.ID != 0 {
			return p, true
		}
	}
	if h.DB.Where("LOWER(name) = LOWER(?)", strings.TrimSpace(it.Name)).Limit(1).Find(&p).Error == nil && p.ID != 0 {
		return p, true
	}
	return p, false
}

// importItem is one reviewed line: either stock for an existing product
// (product_id) or a new product (name, sku, price).
type importItem struct {
	ProductID  uint    `json:"product_id"`
	Quantity   int     `json:"quantity"`
	Name       string  `json:"name"`
	SKU        string  `json:"sku"`
	Price      float64 `json:"price"`
	CategoryID *uint   `json:"category_id"`
}

type importRequest struct {
	SupplierID *uint        `json:"supplier_id"` // set on new products
	Note       string       `json:"note"`
	Items      []importItem `json:"items"`
}

type importResponse struct {
	Created int `json:"created"` // new products
	Updated int `json:"updated"` // existing products restocked
}

// POST /bills/import
//
// Saves the reviewed items in one transaction: either every line is saved
// or none is, so a mistake on line 7 doesn't leave lines 1-6 half-imported.
func (h BillHandler) Import(w http.ResponseWriter, r *http.Request) {
	var req importRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	note := strings.TrimSpace(req.Note)
	if note == "" {
		note = "imported from bill"
	}
	switch {
	case len(req.Items) == 0:
		writeError(w, http.StatusBadRequest, "items is empty")
		return
	case len(req.Items) > 200:
		writeError(w, http.StatusBadRequest, "at most 200 items per bill")
		return
	case len(note) > 500:
		writeError(w, http.StatusBadRequest, "note must be at most 500 characters")
		return
	}
	for i := range req.Items {
		it := &req.Items[i]
		it.Name = strings.TrimSpace(it.Name)
		it.SKU = strings.TrimSpace(it.SKU)
		if it.Quantity <= 0 {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("line %d: quantity must be greater than 0", i+1))
			return
		}
		if it.ProductID == 0 {
			if msg := validateProduct(it.Name, it.SKU, it.Price, 0); msg != "" {
				writeError(w, http.StatusBadRequest, fmt.Sprintf("line %d: %s", i+1, msg))
				return
			}
		}
	}

	by := actor(r)
	var res importResponse
	var failedLine int
	var failedSKU string
	err := h.DB.Transaction(func(tx *gorm.DB) error {
		for i, it := range req.Items {
			failedLine, failedSKU = i+1, it.SKU
			if it.ProductID != 0 {
				if _, err := inventory.StockIn(tx, inventory.Change{
					ProductID: it.ProductID, Quantity: it.Quantity, Note: note, By: by,
				}); err != nil {
					return err
				}
				res.Updated++
				continue
			}
			p := models.Product{
				Name: it.Name, SKU: it.SKU, Price: it.Price, Stock: it.Quantity,
				CategoryID: nilIfZero(it.CategoryID), SupplierID: nilIfZero(req.SupplierID),
			}
			if err := inventory.CreateProduct(tx, &p, by); err != nil {
				return err
			}
			res.Created++
		}
		return nil
	})
	switch {
	case err == nil:
		writeJSON(w, http.StatusCreated, res)
	case errors.Is(err, inventory.ErrProductNotFound):
		writeError(w, http.StatusNotFound, fmt.Sprintf("line %d: product not found", failedLine))
	case errors.Is(err, gorm.ErrDuplicatedKey):
		writeError(w, http.StatusConflict, fmt.Sprintf("line %d: a product with SKU %q already exists", failedLine, failedSKU))
	case errors.Is(err, gorm.ErrForeignKeyViolated):
		writeError(w, http.StatusBadRequest, fmt.Sprintf("line %d: %s", failedLine, missingReference(err)))
	default:
		writeServerError(w, err)
	}
}
