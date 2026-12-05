package handler

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"inventory-management-system/internal/inventory"
	"inventory-management-system/internal/models"

	"gorm.io/gorm"
)

type StockHandler struct {
	DB *gorm.DB
}

// The person making the change isn't in the body: it's the logged-in user.
type stockChangeRequest struct {
	ProductID uint   `json:"product_id"`
	Quantity  int    `json:"quantity"`
	Note      string `json:"note"`
}

// POST /stock/in
func (h StockHandler) In(w http.ResponseWriter, r *http.Request) {
	h.change(w, r, inventory.StockIn)
}

// POST /stock/out
func (h StockHandler) Out(w http.ResponseWriter, r *http.Request) {
	h.change(w, r, inventory.StockOut)
}

type stockFunc func(*gorm.DB, inventory.Change) (models.StockMovement, error)

func (h StockHandler) change(w http.ResponseWriter, r *http.Request, apply stockFunc) {
	var req stockChangeRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	switch {
	case req.ProductID == 0:
		writeError(w, http.StatusBadRequest, "product_id is required")
		return
	case req.Quantity <= 0:
		writeError(w, http.StatusBadRequest, "quantity must be greater than 0")
		return
	case len(req.Note) > 500:
		writeError(w, http.StatusBadRequest, "note must be at most 500 characters")
		return
	}

	movement, err := apply(h.DB, inventory.Change{
		ProductID: req.ProductID,
		Quantity:  req.Quantity,
		Note:      strings.TrimSpace(req.Note),
		By:        actor(r),
	})
	switch {
	case errors.Is(err, inventory.ErrProductNotFound):
		writeError(w, http.StatusNotFound, "product not found")
	case errors.Is(err, inventory.ErrInsufficientStock):
		// 422: the request is valid JSON but breaks a business rule.
		writeError(w, http.StatusUnprocessableEntity, err.Error())
	case errors.Is(err, inventory.ErrInvalidQuantity):
		writeError(w, http.StatusBadRequest, err.Error())
	case err != nil:
		writeServerError(w, err)
	default:
		writeJSON(w, http.StatusCreated, movement)
	}
}

// GET /stock/history?product_id=1&type=OUT&from=2026-12-01&to=2026-12-02&page=1&limit=20
//
// from and to are dates (YYYY-MM-DD, server time zone) or RFC 3339 times.
// A plain date for "to" includes that whole day.
func (h StockHandler) History(w http.ResponseWriter, r *http.Request) {
	pg, err := pagingParams(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	query := r.URL.Query()
	filter := inventory.HistoryFilter{Limit: pg.Limit, Offset: pg.offset()}

	if s := query.Get("product_id"); s != "" {
		if filter.ProductID, err = parseID(s); err != nil {
			writeError(w, http.StatusBadRequest, "invalid product_id")
			return
		}
	}
	if s := query.Get("type"); s != "" {
		t := models.MovementType(strings.ToUpper(s))
		if t != models.MovementInitial && t != models.MovementIn && t != models.MovementOut {
			writeError(w, http.StatusBadRequest, "type must be INITIAL, IN or OUT")
			return
		}
		filter.Type = t
	}
	if s := query.Get("from"); s != "" {
		if filter.From, _, err = parseTime(s); err != nil {
			writeError(w, http.StatusBadRequest, "from: "+err.Error())
			return
		}
	}
	if s := query.Get("to"); s != "" {
		var dateOnly bool
		if filter.To, dateOnly, err = parseTime(s); err != nil {
			writeError(w, http.StatusBadRequest, "to: "+err.Error())
			return
		}
		if dateOnly {
			filter.To = filter.To.AddDate(0, 0, 1) // include the whole day
		}
	}

	movements, total, err := inventory.History(h.DB, filter)
	if err != nil {
		writeServerError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, listResponse{Data: movements, Total: total, Page: pg.Page, Limit: pg.Limit})
}

// GET /stock/low
func (h StockHandler) Low(w http.ResponseWriter, r *http.Request) {
	items, err := inventory.LowStock(h.DB)
	if err != nil {
		writeServerError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, listResponse{Data: items, Total: int64(len(items))})
}

// GET /inventory/summary
func (h StockHandler) Summary(w http.ResponseWriter, r *http.Request) {
	summary, err := inventory.GetSummary(h.DB)
	if err != nil {
		writeServerError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, summary)
}

// parseTime accepts "2026-12-02" or "2026-12-02T15:04:05+05:30".
// dateOnly reports whether a plain date was given.
func parseTime(s string) (t time.Time, dateOnly bool, err error) {
	if t, err := time.ParseInLocation(time.DateOnly, s, time.Local); err == nil {
		return t, true, nil
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t, false, nil
	}
	return time.Time{}, false, fmt.Errorf("%q is not a date (YYYY-MM-DD) or RFC 3339 time", s)
}
