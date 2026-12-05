package handler_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"inventory-management-system/internal/handler"
)

// A React app on an allowed origin can call the API from the browser; any
// other website can't.
func TestCORS(t *testing.T) {
	c := newClient(t) // allows http://localhost:5173

	send := func(method, path, origin string, headers map[string]string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, nil)
		req.Header.Set("Origin", origin)
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		rec := httptest.NewRecorder()
		c.server.ServeHTTP(rec, req)
		return rec
	}

	// The browser's preflight check before a request with a token. It carries
	// no token itself, so it must not get 401.
	preflight := map[string]string{
		"Access-Control-Request-Method":  "POST",
		"Access-Control-Request-Headers": "authorization,content-type",
	}
	rec := send("OPTIONS", "/products", "http://localhost:5173", preflight)
	if rec.Code >= 300 {
		t.Fatalf("preflight status %d, want 2xx", rec.Code)
	}
	if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "http://localhost:5173" {
		t.Fatalf("preflight Allow-Origin = %q", got)
	}
	if got := strings.ToLower(rec.Header().Get("Access-Control-Allow-Headers")); !strings.Contains(got, "authorization") {
		t.Fatalf("preflight Allow-Headers = %q, must include Authorization", got)
	}

	// The real request from the allowed origin gets the header too.
	rec = send("GET", "/products", "http://localhost:5173", map[string]string{"Authorization": "Bearer " + c.token})
	if rec.Code != 200 || rec.Header().Get("Access-Control-Allow-Origin") != "http://localhost:5173" {
		t.Fatalf("GET from allowed origin: status %d, Allow-Origin %q", rec.Code, rec.Header().Get("Access-Control-Allow-Origin"))
	}

	// Another website gets no permission, so the browser blocks it.
	rec = send("OPTIONS", "/products", "https://evil.example", preflight)
	if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "" {
		t.Fatalf("unknown origin got Allow-Origin %q", got)
	}
}

func TestRegistrationCanBeTurnedOff(t *testing.T) {
	c := newClientWith(t, handler.Options{AllowRegistration: false}) // Asha registered before it was turned off

	code, body := c.withToken("").do("POST", "/auth/register", `{"name":"Ravi","email":"ravi@example.com","password":"password1"}`)
	if code != http.StatusForbidden || body["error"] != "registration is disabled" {
		t.Fatalf("register while disabled: %d %v", code, body)
	}
	// Existing users can still log in and use the API.
	c.withToken("").mustDo(200, "POST", "/auth/login", `{"email":"asha@example.com","password":"secret123"}`)
	c.mustDo(200, "GET", "/products", "")
}
