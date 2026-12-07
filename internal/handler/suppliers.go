package handler

import (
	"net/http"
	"net/mail"
	"strings"

	"inventory-management-system/internal/models"

	"gorm.io/gorm"
)

type SupplierHandler struct {
	DB *gorm.DB
}

// GET /suppliers
func (h SupplierHandler) List(w http.ResponseWriter, r *http.Request) {
	suppliers := []models.Supplier{}
	if err := h.DB.Order("name, id").Find(&suppliers).Error; err != nil {
		writeServerError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, listResponse{Data: suppliers, Total: int64(len(suppliers))})
}

// POST /suppliers
func (h SupplierHandler) Create(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name  string `json:"name"`
		Email string `json:"email"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	req.Email = strings.TrimSpace(req.Email)

	switch {
	case req.Name == "":
		writeError(w, http.StatusBadRequest, "name is required")
		return
	case len(req.Name) > 200:
		writeError(w, http.StatusBadRequest, "name must be at most 200 characters")
		return
	case req.Email != "" && !validEmail(req.Email):
		writeError(w, http.StatusBadRequest, "email is not a valid address")
		return
	}

	supplier := models.Supplier{Name: req.Name, Email: req.Email}
	if err := h.DB.Create(&supplier).Error; err != nil {
		writeServerError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, supplier)
}

// DELETE /suppliers/{id}
//
// Refused with 409 while a product still has this supplier.
func (h SupplierHandler) Delete(w http.ResponseWriter, r *http.Request) {
	deleteUnlessUsed(w, r, h.DB, "supplier", "supplier_id", &models.Supplier{})
}

func validEmail(s string) bool {
	addr, err := mail.ParseAddress(s)
	return err == nil && addr.Address == s && len(s) <= 200
}
