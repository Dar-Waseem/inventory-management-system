package handler_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"inventory-management-system/internal/auth"
	"inventory-management-system/internal/handler"
	"inventory-management-system/internal/testdb"
)

const testSecret = "test-secret-that-is-at-least-32-characters"

// client sends requests to the real router backed by a real database.
type client struct {
	t      *testing.T
	server http.Handler
	token  string // sent as "Authorization: Bearer <token>" when set
}

// newClient starts with an empty database, registers the user Asha and logs
// in, so every request it sends is authenticated.
func newClient(t *testing.T) client {
	return newClientWith(t, handler.Options{
		AllowedOrigins:    []string{"http://localhost:5173"},
		AllowRegistration: true,
	})
}

func newClientWith(t *testing.T, opts handler.Options) client {
	tokens := auth.NewTokens(testSecret, time.Hour)
	db := testdb.Open(t, "test_handler")
	// Register Asha with registration switched on, then build the router
	// the test asked for.
	setup := client{t: t, server: handler.NewRouter(db, tokens, handler.Options{AllowRegistration: true})}
	setup.mustDo(201, "POST", "/auth/register", `{"name":"Asha","email":"asha@example.com","password":"secret123"}`)

	c := client{t: t, server: handler.NewRouter(db, tokens, opts)}
	login := c.mustDo(200, "POST", "/auth/login", `{"email":"asha@example.com","password":"secret123"}`)
	c.token = login["token"].(string)
	return c
}

// withToken returns a copy of the client that sends a different token
// ("" sends none).
func (c client) withToken(token string) client {
	c.token = token
	return c
}

// do sends a request and decodes the JSON response into a map.
func (c client) do(method, path, body string) (int, map[string]any) {
	c.t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	rec := httptest.NewRecorder()
	c.server.ServeHTTP(rec, req)

	var out map[string]any
	if rec.Body.Len() > 0 {
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			c.t.Fatalf("%s %s: response is not JSON: %s", method, path, rec.Body.String())
		}
	}
	return rec.Code, out
}

// mustDo is do, but fails the test if the status code isn't the expected one.
func (c client) mustDo(want int, method, path, body string) map[string]any {
	c.t.Helper()
	code, out := c.do(method, path, body)
	if code != want {
		c.t.Fatalf("%s %s: status %d, want %d; body: %v", method, path, code, want, out)
	}
	return out
}

func num(v any) int { return int(v.(float64)) }

func data(out map[string]any) []map[string]any {
	var rows []map[string]any
	for _, r := range out["data"].([]any) {
		rows = append(rows, r.(map[string]any))
	}
	return rows
}

// Walks through the five scenarios from the spec over HTTP.
func TestSpecScenarios(t *testing.T) {
	c := newClient(t)

	// 1. Add a new product with 20 keyboards.
	kb := c.mustDo(201, "POST", "/products",
		`{"name":"Keyboard","sku":"KB-001","price":1000,"stock":20,"min_stock":5}`)
	id := num(kb["id"])
	if num(kb["stock"]) != 20 || kb["price"].(float64) != 1000 {
		t.Fatalf("created product = %v", kb)
	}

	// 2. Stock in: 30 more arrive. Same product, now 50.
	in := c.mustDo(201, "POST", "/stock/in",
		fmt.Sprintf(`{"product_id":%d,"quantity":30,"note":"Purchase"}`, id))
	if num(in["stock_before"]) != 20 || num(in["stock_after"]) != 50 || in["type"] != "IN" {
		t.Fatalf("stock in = %v", in)
	}
	list := c.mustDo(200, "GET", "/products", "")
	if num(list["total"]) != 1 {
		t.Fatalf("stock in created a second product: %v", list)
	}

	// 3. Stock out: sell 5, then 10.
	c.mustDo(201, "POST", "/stock/out", fmt.Sprintf(`{"product_id":%d,"quantity":5,"note":"Sale"}`, id))
	out := c.mustDo(201, "POST", "/stock/out", fmt.Sprintf(`{"product_id":%d,"quantity":10,"note":"Sale"}`, id))
	if num(out["stock_after"]) != 35 || num(out["quantity"]) != -10 {
		t.Fatalf("stock out = %v", out)
	}

	// Stock can never become negative.
	code, body := c.do("POST", "/stock/out", fmt.Sprintf(`{"product_id":%d,"quantity":100}`, id))
	if code != http.StatusUnprocessableEntity || !strings.Contains(body["error"].(string), "only 35 in stock") {
		t.Fatalf("overselling: status %d, body %v", code, body)
	}
	if got := c.mustDo(200, "GET", fmt.Sprintf("/products/%d", id), ""); num(got["stock"]) != 35 {
		t.Fatalf("stock after refused sale = %v, want 35", got["stock"])
	}

	// 4. Low-stock alert: mouse has 5, minimum 10.
	c.mustDo(201, "POST", "/products", `{"name":"Mouse","sku":"MOU-001","price":500,"stock":5,"min_stock":10}`)
	low := data(c.mustDo(200, "GET", "/stock/low", ""))
	if len(low) != 1 || low[0]["name"] != "Mouse" || num(low[0]["restock_needed"]) != 5 {
		t.Fatalf("low stock = %v", low)
	}

	// 5. History explains 50 yesterday → 35 today. Newest first.
	history := data(c.mustDo(200, "GET", fmt.Sprintf("/stock/history?product_id=%d", id), ""))
	var got []string
	for _, m := range history {
		got = append(got, fmt.Sprintf("%s %+d → %d", m["type"], num(m["quantity"]), num(m["stock_after"])))
	}
	want := []string{"OUT -10 → 35", "OUT -5 → 45", "IN +30 → 50", "INITIAL +20 → 20"}
	if strings.Join(got, ", ") != strings.Join(want, ", ") {
		t.Fatalf("history:\n got %v\nwant %v", got, want)
	}
	if history[0]["product"].(map[string]any)["name"] != "Keyboard" {
		t.Errorf("history entries should include the product")
	}
	// "Who changed the stock?" comes from the login token, for every entry.
	me := c.mustDo(200, "GET", "/auth/me", "")
	for _, m := range history {
		if m["performed_by"] != "Asha" || num(m["user_id"]) != num(me["id"]) {
			t.Errorf("entry %v: performed_by=%v user_id=%v, want Asha / %v",
				m["id"], m["performed_by"], m["user_id"], me["id"])
		}
	}

	// Filters: only sales; and a date range that ends before today is empty.
	sales := c.mustDo(200, "GET", fmt.Sprintf("/stock/history?product_id=%d&type=out", id), "")
	if num(sales["total"]) != 2 {
		t.Errorf("sales in history = %v, want 2", sales["total"])
	}
	old := c.mustDo(200, "GET", "/stock/history?to=2000-01-01", "")
	if num(old["total"]) != 0 {
		t.Errorf("history before 2000 = %v, want 0", old["total"])
	}
}

func TestUpdateCannotChangeStock(t *testing.T) {
	c := newClient(t)
	p := c.mustDo(201, "POST", "/products", `{"name":"Keyboard","sku":"KB-001","price":1000,"stock":20}`)
	path := fmt.Sprintf("/products/%d", num(p["id"]))

	code, body := c.do("PUT", path, `{"stock":999}`)
	if code != 400 || !strings.Contains(body["error"].(string), "/stock/in") {
		t.Fatalf("PUT with stock: status %d, body %v", code, body)
	}

	// Other fields can be changed, and stock is untouched.
	updated := c.mustDo(200, "PUT", path, `{"name":"Mechanical Keyboard","price":1499.50,"min_stock":8}`)
	if updated["name"] != "Mechanical Keyboard" || updated["price"].(float64) != 1499.5 ||
		num(updated["min_stock"]) != 8 || num(updated["stock"]) != 20 || updated["sku"] != "KB-001" {
		t.Fatalf("updated = %v", updated)
	}
}

func TestDeleteKeepsHistoryAndFreesSKU(t *testing.T) {
	c := newClient(t)
	p := c.mustDo(201, "POST", "/products", `{"name":"Keyboard","sku":"KB-001","price":1000,"stock":20}`)
	id := num(p["id"])

	code, _ := c.do("POST", "/products", `{"name":"Another","sku":"KB-001","price":1}`)
	if code != http.StatusConflict {
		t.Fatalf("duplicate SKU: status %d, want 409", code)
	}

	c.mustDo(204, "DELETE", fmt.Sprintf("/products/%d", id), "")
	c.mustDo(404, "GET", fmt.Sprintf("/products/%d", id), "")
	c.mustDo(404, "DELETE", fmt.Sprintf("/products/%d", id), "")
	c.mustDo(404, "POST", "/stock/in", fmt.Sprintf(`{"product_id":%d,"quantity":1}`, id))

	history := c.mustDo(200, "GET", fmt.Sprintf("/stock/history?product_id=%d", id), "")
	if num(history["total"]) != 1 {
		t.Fatalf("history of deleted product = %v, want 1 entry", history["total"])
	}

	c.mustDo(201, "POST", "/products", `{"name":"New Keyboard","sku":"KB-001","price":1200}`)
}

func TestCategoriesAndSuppliers(t *testing.T) {
	c := newClient(t)

	cat := c.mustDo(201, "POST", "/categories", `{"name":"Electronics"}`)
	c.mustDo(409, "POST", "/categories", `{"name":"Electronics"}`)
	c.mustDo(400, "POST", "/categories", `{"name":"  "}`)
	c.mustDo(201, "POST", "/categories", `{"name":"Clothing"}`)
	cats := data(c.mustDo(200, "GET", "/categories", ""))
	if len(cats) != 2 || cats[0]["name"] != "Clothing" {
		t.Fatalf("categories = %v", cats)
	}

	sup := c.mustDo(201, "POST", "/suppliers", `{"name":"Acme Distributors","email":"orders@acme.example"}`)
	c.mustDo(400, "POST", "/suppliers", `{"name":"Bad","email":"not-an-email"}`)
	if len(data(c.mustDo(200, "GET", "/suppliers", ""))) != 1 {
		t.Fatal("expected 1 supplier")
	}

	// A product linked to both, and filtered by category.
	p := c.mustDo(201, "POST", "/products", fmt.Sprintf(
		`{"name":"Laptop","sku":"LAP-001","price":50000,"category_id":%d,"supplier_id":%d}`,
		num(cat["id"]), num(sup["id"])))
	if p["category"].(map[string]any)["name"] != "Electronics" || p["supplier"].(map[string]any)["name"] != "Acme Distributors" {
		t.Fatalf("product = %v", p)
	}
	c.mustDo(201, "POST", "/products", `{"name":"T-Shirt","sku":"TS-001","price":300}`)
	byCat := c.mustDo(200, "GET", fmt.Sprintf("/products?category_id=%d", num(cat["id"])), "")
	if num(byCat["total"]) != 1 {
		t.Fatalf("products in Electronics = %v, want 1", byCat["total"])
	}

	// Unknown category or supplier IDs are rejected with a clear message.
	_, body := c.do("POST", "/products", `{"name":"X","sku":"X-1","price":1,"category_id":999}`)
	if body["error"] != "category_id does not match any category" {
		t.Fatalf("unknown category: %v", body)
	}
	_, body = c.do("POST", "/products", `{"name":"X","sku":"X-1","price":1,"supplier_id":999}`)
	if body["error"] != "supplier_id does not match any supplier" {
		t.Fatalf("unknown supplier: %v", body)
	}
}

func TestProductSearchAndPaging(t *testing.T) {
	c := newClient(t)
	for i, name := range []string{"Laptop", "Keyboard", "Mouse", "Gaming Mouse", "Monitor"} {
		c.mustDo(201, "POST", "/products", fmt.Sprintf(`{"name":%q,"sku":"SKU-%d","price":10}`, name, i))
	}

	mice := c.mustDo(200, "GET", "/products?q=mouse", "")
	if num(mice["total"]) != 2 {
		t.Fatalf("search 'mouse' = %v, want 2", mice["total"])
	}
	// % must be treated as a normal character, not a wildcard.
	if num(c.mustDo(200, "GET", "/products?q=%25", "")["total"]) != 0 {
		t.Fatal("search for '%' matched products")
	}

	page := c.mustDo(200, "GET", "/products?limit=2&page=3", "")
	rows := data(page)
	if num(page["total"]) != 5 || len(rows) != 1 || rows[0]["name"] != "Mouse" {
		t.Fatalf("page 3 of 2 = %v", page)
	}
	c.mustDo(400, "GET", "/products?limit=1000", "")
}

func TestSummaryEndpoint(t *testing.T) {
	c := newClient(t)
	c.mustDo(201, "POST", "/products", `{"name":"Laptop","sku":"LAP-001","price":50000,"stock":10}`)
	c.mustDo(201, "POST", "/products", `{"name":"Keyboard","sku":"KB-001","price":1000,"stock":25,"min_stock":5}`)
	c.mustDo(201, "POST", "/products", `{"name":"Mouse","sku":"MOU-001","price":500,"stock":5,"min_stock":10}`)
	c.mustDo(201, "POST", "/products", `{"name":"Monitor","sku":"MON-001","price":12000,"stock":3,"min_stock":5}`)

	s := c.mustDo(200, "GET", "/inventory/summary", "")
	if num(s["total_products"]) != 4 || num(s["total_units"]) != 43 ||
		s["total_value"].(float64) != 563500 || num(s["low_stock_products"]) != 2 {
		t.Fatalf("summary = %v", s)
	}
}

func TestBadRequests(t *testing.T) {
	c := newClient(t)
	cases := []struct {
		method, path, body string
		want               int
		errContains        string
	}{
		{"POST", "/products", `{"sku":"A","price":1}`, 400, "name is required"},
		{"POST", "/products", `{"name":"A","price":1}`, 400, "sku is required"},
		{"POST", "/products", `{"name":"A","sku":"A"}`, 400, "price is required"},
		{"POST", "/products", `{"name":"A","sku":"A","price":-1}`, 400, "price cannot be negative"},
		{"POST", "/products", `{"name":"A","sku":"A","price":1,"stock":-5}`, 400, "stock cannot be negative"},
		{"POST", "/products", `{"name":"A","sku":"A","price":1,"minStock":5}`, 400, "unknown field"},
		{"POST", "/products", `not json`, 400, "invalid JSON"},
		{"POST", "/products", ``, 400, "empty"},
		{"GET", "/products/abc", ``, 400, "invalid id"},
		{"GET", "/products/12345", ``, 404, "product not found"},
		{"PUT", "/products/12345", `{"name":"x"}`, 404, "product not found"},
		{"POST", "/stock/in", `{"quantity":1}`, 400, "product_id is required"},
		{"POST", "/stock/in", `{"product_id":1,"quantity":0}`, 400, "greater than 0"},
		{"POST", "/stock/out", `{"product_id":1,"quantity":-2}`, 400, "greater than 0"},
		{"POST", "/stock/out", `{"product_id":12345,"quantity":1}`, 404, "product not found"},
		{"GET", "/stock/history?type=LOST", ``, 400, "type must be"},
		{"GET", "/stock/history?from=yesterday", ``, 400, "not a date"},
		{"GET", "/nope", ``, 404, "route not found"},
		{"PATCH", "/products", ``, 405, "method not allowed"},
	}
	for _, tc := range cases {
		code, body := c.do(tc.method, tc.path, tc.body)
		msg, _ := body["error"].(string)
		if code != tc.want || !strings.Contains(msg, tc.errContains) {
			t.Errorf("%s %s %s: got %d %q, want %d containing %q",
				tc.method, tc.path, tc.body, code, msg, tc.want, tc.errContains)
		}
	}
}
