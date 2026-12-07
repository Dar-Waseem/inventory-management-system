package handler

import (
	"errors"
	"fmt"
	"net/http"
	"strings"

	"inventory-management-system/internal/models"

	"gorm.io/gorm"
)

type CategoryHandler struct {
	DB *gorm.DB
}

// GET /categories
func (h CategoryHandler) List(w http.ResponseWriter, r *http.Request) {
	categories := []models.Category{}
	if err := h.DB.Order("name").Find(&categories).Error; err != nil {
		writeServerError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, listResponse{Data: categories, Total: int64(len(categories))})
}

// POST /categories
func (h CategoryHandler) Create(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name string `json:"name"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" {
		writeError(w, http.StatusBadRequest, "name is required")
		return
	}
	if len(req.Name) > 100 {
		writeError(w, http.StatusBadRequest, "name must be at most 100 characters")
		return
	}

	category := models.Category{Name: req.Name}
	err := h.DB.Create(&category).Error
	if errors.Is(err, gorm.ErrDuplicatedKey) {
		writeError(w, http.StatusConflict, fmt.Sprintf("category %q already exists", req.Name))
		return
	}
	if err != nil {
		writeServerError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, category)
}

// DELETE /categories/{id}
//
// Refused with 409 while a product is still in the category.
func (h CategoryHandler) Delete(w http.ResponseWriter, r *http.Request) {
	deleteUnlessUsed(w, r, h.DB, "category", "category_id", &models.Category{})
}
