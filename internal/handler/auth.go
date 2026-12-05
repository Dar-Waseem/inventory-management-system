package handler

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"inventory-management-system/internal/auth"
	"inventory-management-system/internal/inventory"
	"inventory-management-system/internal/models"

	"gorm.io/gorm"
)

type AuthHandler struct {
	DB                *gorm.DB
	Tokens            *auth.Tokens
	AllowRegistration bool
}

type registerRequest struct {
	Name     string `json:"name"`
	Email    string `json:"email"`
	Password string `json:"password"`
}

type loginRequest struct {
	Email    string `json:"email"`
	Password string `json:"password"`
}

type loginResponse struct {
	Token     string      `json:"token"`
	TokenType string      `json:"token_type"`
	ExpiresAt time.Time   `json:"expires_at"`
	User      models.User `json:"user"`
}

// POST /auth/register
func (h AuthHandler) Register(w http.ResponseWriter, r *http.Request) {
	if !h.AllowRegistration {
		writeError(w, http.StatusForbidden, "registration is disabled")
		return
	}
	var req registerRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	req.Email = normalizeEmail(req.Email)

	switch {
	case req.Name == "":
		writeError(w, http.StatusBadRequest, "name is required")
		return
	case len(req.Name) > 100:
		writeError(w, http.StatusBadRequest, "name must be at most 100 characters")
		return
	case req.Email == "":
		writeError(w, http.StatusBadRequest, "email is required")
		return
	case !validEmail(req.Email):
		writeError(w, http.StatusBadRequest, "email is not a valid address")
		return
	case len(req.Password) < 8:
		writeError(w, http.StatusBadRequest, "password must be at least 8 characters")
		return
	case len(req.Password) > 72: // bcrypt only uses the first 72 bytes
		writeError(w, http.StatusBadRequest, "password must be at most 72 characters")
		return
	}

	hash, err := auth.HashPassword(req.Password)
	if err != nil {
		writeServerError(w, err)
		return
	}
	user := models.User{Name: req.Name, Email: req.Email, PasswordHash: hash}
	err = h.DB.Create(&user).Error
	if errors.Is(err, gorm.ErrDuplicatedKey) {
		writeError(w, http.StatusConflict, "an account with this email already exists")
		return
	}
	if err != nil {
		writeServerError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, user)
}

// POST /auth/login
func (h AuthHandler) Login(w http.ResponseWriter, r *http.Request) {
	var req loginRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	req.Email = normalizeEmail(req.Email)
	if req.Email == "" || req.Password == "" {
		writeError(w, http.StatusBadRequest, "email and password are required")
		return
	}

	// The same message for "no such email" and "wrong password", so the
	// response doesn't tell an attacker which one they got right.
	const badLogin = "invalid email or password"

	var user models.User
	err := h.DB.Where("email = ?", req.Email).First(&user).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		writeError(w, http.StatusUnauthorized, badLogin)
		return
	}
	if err != nil {
		writeServerError(w, err)
		return
	}
	if !auth.CheckPassword(user.PasswordHash, req.Password) {
		writeError(w, http.StatusUnauthorized, badLogin)
		return
	}

	token, expires, err := h.Tokens.Issue(user)
	if err != nil {
		writeServerError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, loginResponse{Token: token, TokenType: "Bearer", ExpiresAt: expires, User: user})
}

// GET /auth/me returns the logged-in user.
func (h AuthHandler) Me(w http.ResponseWriter, r *http.Request) {
	var user models.User
	err := h.DB.First(&user, currentUser(r).ID).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		writeError(w, http.StatusNotFound, "user no longer exists")
		return
	}
	if err != nil {
		writeServerError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, user)
}

type userContextKey struct{}

// RequireAuth only lets a request through if it has a valid
// "Authorization: Bearer <token>" header. It stores the logged-in user in the
// request context, where handlers read it with currentUser.
func RequireAuth(tokens *auth.Tokens) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			scheme, token, ok := strings.Cut(r.Header.Get("Authorization"), " ")
			if !ok || !strings.EqualFold(scheme, "Bearer") || strings.TrimSpace(token) == "" {
				w.Header().Set("WWW-Authenticate", "Bearer")
				writeError(w, http.StatusUnauthorized, "missing token: send the header Authorization: Bearer <token>")
				return
			}
			user, err := tokens.Parse(strings.TrimSpace(token))
			if err != nil {
				w.Header().Set("WWW-Authenticate", `Bearer error="invalid_token"`)
				writeError(w, http.StatusUnauthorized, "invalid or expired token, please log in again")
				return
			}
			ctx := context.WithValue(r.Context(), userContextKey{}, user)
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

// currentUser returns the logged-in user. Only call it in handlers behind RequireAuth.
func currentUser(r *http.Request) auth.Identity {
	user, _ := r.Context().Value(userContextKey{}).(auth.Identity)
	return user
}

// actor turns the logged-in user into the "who did this" for the stock history.
func actor(r *http.Request) inventory.Actor {
	user := currentUser(r)
	return inventory.Actor{UserID: user.ID, Name: user.Name}
}

// normalizeEmail makes "Asha@Example.com " and "asha@example.com" the same account.
func normalizeEmail(s string) string {
	return strings.ToLower(strings.TrimSpace(s))
}
