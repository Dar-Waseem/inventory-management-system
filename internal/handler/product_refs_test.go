package handler_test

import (
	"fmt"
	"testing"
)

// Sending 0 for category_id or supplier_id means "none", so a product can be
// taken out of its category or supplier again.
func TestCategoryAndSupplierCanBeRemoved(t *testing.T) {
	c := newClient(t)
	cat := c.mustDo(201, "POST", "/categories", `{"name":"Electronics"}`)
	sup := c.mustDo(201, "POST", "/suppliers", `{"name":"Acme"}`)

	p := c.mustDo(201, "POST", "/products", fmt.Sprintf(
		`{"name":"Laptop","sku":"LAP-1","price":1,"category_id":%d,"supplier_id":%d}`, num(cat["id"]), num(sup["id"])))
	path := fmt.Sprintf("/products/%d", num(p["id"]))

	updated := c.mustDo(200, "PUT", path, `{"category_id":0,"supplier_id":0}`)
	if updated["category_id"] != nil || updated["supplier_id"] != nil || updated["category"] != nil {
		t.Fatalf("after removing: %v", updated)
	}

	// Leaving the fields out keeps them unchanged.
	c.mustDo(200, "PUT", path, fmt.Sprintf(`{"category_id":%d}`, num(cat["id"])))
	again := c.mustDo(200, "PUT", path, `{"name":"Laptop Pro"}`)
	if num(again["category_id"]) != num(cat["id"]) {
		t.Fatalf("category was lost on an unrelated update: %v", again)
	}

	// 0 on create also means none.
	none := c.mustDo(201, "POST", "/products", `{"name":"Cable","sku":"CAB-1","price":1,"category_id":0,"supplier_id":0}`)
	if none["category_id"] != nil || none["supplier_id"] != nil {
		t.Fatalf("create with 0: %v", none)
	}
}
