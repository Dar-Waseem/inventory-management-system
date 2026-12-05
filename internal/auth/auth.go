// Package auth hashes passwords and creates and checks login tokens (JWTs).
package auth

import (
	"errors"
	"strconv"
	"time"

	"inventory-management-system/internal/models"

	"github.com/golang-jwt/jwt/v5"
	"golang.org/x/crypto/bcrypt"
)

var ErrInvalidToken = errors.New("invalid or expired token")

// HashPassword returns a bcrypt hash of the password. Only the hash is
// stored, never the password itself.
func HashPassword(password string) (string, error) {
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	return string(hash), err
}

// CheckPassword reports whether password matches the stored hash.
func CheckPassword(hash, password string) bool {
	return bcrypt.CompareHashAndPassword([]byte(hash), []byte(password)) == nil
}

// Identity is the logged-in user, as read from a valid token.
type Identity struct {
	ID    uint
	Name  string
	Email string
}

// claims is what goes inside a token. The user ID is the standard "sub"
// (subject) claim.
type claims struct {
	Name  string `json:"name"`
	Email string `json:"email"`
	jwt.RegisteredClaims
}

// Tokens creates and checks tokens signed with a secret key.
type Tokens struct {
	secret []byte
	ttl    time.Duration
}

// NewTokens returns a Tokens whose tokens are valid for ttl.
func NewTokens(secret string, ttl time.Duration) *Tokens {
	return &Tokens{secret: []byte(secret), ttl: ttl}
}

// Issue creates a signed token for the user and returns it with its expiry time.
func (t *Tokens) Issue(user models.User) (string, time.Time, error) {
	now := time.Now()
	expires := now.Add(t.ttl)
	token := jwt.NewWithClaims(jwt.SigningMethodHS256, claims{
		Name:  user.Name,
		Email: user.Email,
		RegisteredClaims: jwt.RegisteredClaims{
			Subject:   strconv.FormatUint(uint64(user.ID), 10),
			IssuedAt:  jwt.NewNumericDate(now),
			ExpiresAt: jwt.NewNumericDate(expires),
		},
	})
	signed, err := token.SignedString(t.secret)
	return signed, expires, err
}

// Parse checks the token's signature and expiry and returns who it belongs to.
func (t *Tokens) Parse(tokenString string) (Identity, error) {
	var c claims
	_, err := jwt.ParseWithClaims(tokenString, &c,
		func(*jwt.Token) (any, error) { return t.secret, nil },
		// Only accept the algorithm we sign with. This blocks tricks like
		// a token that claims "alg": "none".
		jwt.WithValidMethods([]string{jwt.SigningMethodHS256.Alg()}),
		jwt.WithExpirationRequired(),
	)
	if err != nil {
		return Identity{}, ErrInvalidToken
	}
	id, err := strconv.ParseUint(c.Subject, 10, 32)
	if err != nil || id == 0 {
		return Identity{}, ErrInvalidToken
	}
	return Identity{ID: uint(id), Name: c.Name, Email: c.Email}, nil
}
