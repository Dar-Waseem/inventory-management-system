package handler_test

import (
	"encoding/base64"
	"strings"
	"testing"
	"time"

	"inventory-management-system/internal/auth"
	"inventory-management-system/internal/models"

	"github.com/golang-jwt/jwt/v5"
)

func TestRegister(t *testing.T) {
	c := newClient(t).withToken("") // newClient already registered asha@example.com

	user := c.mustDo(201, "POST", "/auth/register", `{"name":"Ravi","email":"  Ravi@Example.COM ","password":"password1"}`)
	if user["email"] != "ravi@example.com" || user["name"] != "Ravi" {
		t.Fatalf("registered user = %v", user)
	}
	for key := range user {
		if strings.Contains(key, "password") {
			t.Fatalf("response leaks %q: %v", key, user)
		}
	}

	cases := []struct {
		body, errContains string
		want              int
	}{
		{`{"email":"a@example.com","password":"password1"}`, "name is required", 400},
		{`{"name":"A","password":"password1"}`, "email is required", 400},
		{`{"name":"A","email":"not-an-email","password":"password1"}`, "not a valid address", 400},
		{`{"name":"A","email":"a@example.com","password":"short"}`, "at least 8", 400},
		{`{"name":"A","email":"a@example.com","password":"` + strings.Repeat("x", 73) + `"}`, "at most 72", 400},
		{`{"name":"Asha 2","email":"ASHA@example.com","password":"password1"}`, "already exists", 409},
	}
	for _, tc := range cases {
		code, body := c.do("POST", "/auth/register", tc.body)
		msg, _ := body["error"].(string)
		if code != tc.want || !strings.Contains(msg, tc.errContains) {
			t.Errorf("register %s: got %d %q, want %d containing %q", tc.body, code, msg, tc.want, tc.errContains)
		}
	}
}

func TestLogin(t *testing.T) {
	c := newClient(t).withToken("")

	// Email is case-insensitive; the response has a token and the user.
	login := c.mustDo(200, "POST", "/auth/login", `{"email":"ASHA@example.com","password":"secret123"}`)
	if login["token"] == "" || login["token_type"] != "Bearer" || login["expires_at"] == nil {
		t.Fatalf("login = %v", login)
	}
	if login["user"].(map[string]any)["name"] != "Asha" {
		t.Fatalf("login user = %v", login["user"])
	}

	// Wrong password and unknown email get the same answer.
	for _, body := range []string{
		`{"email":"asha@example.com","password":"wrong-password"}`,
		`{"email":"nobody@example.com","password":"secret123"}`,
	} {
		code, out := c.do("POST", "/auth/login", body)
		if code != 401 || out["error"] != "invalid email or password" {
			t.Errorf("login %s: got %d %v, want 401 invalid email or password", body, code, out)
		}
	}
	c.mustDo(400, "POST", "/auth/login", `{"email":"asha@example.com"}`)
}

func TestProtectedRoutesNeedAValidToken(t *testing.T) {
	c := newClient(t)

	// Public routes work without a token.
	c.withToken("").mustDo(200, "GET", "/health", "")

	// With the login token, protected routes work and /auth/me knows who we are.
	me := c.mustDo(200, "GET", "/auth/me", "")
	if me["email"] != "asha@example.com" {
		t.Fatalf("me = %v", me)
	}

	// Tokens that must all be refused.
	expired, _, _ := auth.NewTokens(testSecret, -time.Minute).Issue(models.User{ID: 1, Name: "Asha"})
	otherSecret, _, _ := auth.NewTokens("a-completely-different-secret-of-32+-chars", time.Hour).Issue(models.User{ID: 1, Name: "Asha"})
	unsigned, _ := jwt.NewWithClaims(jwt.SigningMethodNone, jwt.MapClaims{
		"sub": "1", "name": "Asha", "exp": time.Now().Add(time.Hour).Unix(),
	}).SignedString(jwt.UnsafeAllowNoneSignatureType)
	// Keep the real signature but swap in a payload claiming to be user 2.
	parts := strings.Split(c.token, ".")
	forged := base64.RawURLEncoding.EncodeToString([]byte(`{"sub":"2","name":"Admin","exp":9999999999}`))
	tampered := parts[0] + "." + forged + "." + parts[2]

	bad := map[string]string{
		"no token":            "",
		"garbage":             "not-a-jwt",
		"expired":             expired,
		"signed with another": otherSecret,
		`"alg": "none"`:       unsigned,
		"tampered payload":    tampered,
	}
	for name, token := range bad {
		for _, route := range []string{"/products", "/stock/low", "/auth/me"} {
			code, out := c.withToken(token).do("GET", route, "")
			if code != 401 {
				t.Errorf("%s on %s: status %d %v, want 401", name, route, code, out)
			}
		}
	}

	// A write without a token must not change anything.
	c.withToken("").do("POST", "/products", `{"name":"Sneaky","sku":"SNK-1","price":1}`)
	if list := c.mustDo(200, "GET", "/products", ""); num(list["total"]) != 0 {
		t.Fatalf("product created without a token: %v", list)
	}
}

// performed_by can't be faked any more: it comes from the token.
func TestPerformedByCannotBeSentInBody(t *testing.T) {
	c := newClient(t)
	code, out := c.do("POST", "/products", `{"name":"K","sku":"K-1","price":1,"stock":5,"performed_by":"someone-else"}`)
	if code != 400 || !strings.Contains(out["error"].(string), "performed_by") {
		t.Fatalf("got %d %v, want 400 about performed_by", code, out)
	}
}
