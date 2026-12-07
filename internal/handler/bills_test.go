package handler_test

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
)

func TestBillImport(t *testing.T) {
	c := newClient(t)
	kb := c.mustDo(201, "POST", "/products", `{"name":"Keyboard","sku":"KB-001","price":1000,"stock":5}`)
	id := num(kb["id"])

	// One existing product restocked, one new product created.
	res := c.mustDo(201, "POST", "/bills/import", fmt.Sprintf(`{"items":[
		{"product_id":%d,"quantity":10},
		{"name":"Mouse","sku":"MOU-001","price":500,"quantity":3}]}`, id))
	if num(res["created"]) != 1 || num(res["updated"]) != 1 {
		t.Fatalf("import = %v", res)
	}
	if got := c.mustDo(200, "GET", fmt.Sprintf("/products/%d", id), ""); num(got["stock"]) != 15 {
		t.Fatalf("keyboard stock = %v, want 15", got["stock"])
	}

	// A bad line rolls back the whole bill: the keyboard stays at 15.
	code, body := c.do("POST", "/bills/import", fmt.Sprintf(`{"items":[
		{"product_id":%d,"quantity":10},
		{"name":"Mouse again","sku":"MOU-001","price":500,"quantity":1}]}`, id))
	if code != http.StatusConflict || !strings.HasPrefix(body["error"].(string), "line 2:") {
		t.Fatalf("duplicate SKU: status %d, body %v", code, body)
	}
	if got := c.mustDo(200, "GET", fmt.Sprintf("/products/%d", id), ""); num(got["stock"]) != 15 {
		t.Fatalf("keyboard stock after failed import = %v, want 15", got["stock"])
	}

	// Without an API key, scanning is switched off rather than crashing.
	if code, _ := c.do("POST", "/bills/scan", ""); code != http.StatusServiceUnavailable {
		t.Fatalf("scan without key: status %d, want 503", code)
	}
}
