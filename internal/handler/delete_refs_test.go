package handler_test

import (
	"fmt"
	"strings"
	"testing"
)

// A category or supplier can only be deleted once no product uses it.
// Deleted products don't count, and their stock history is kept.
func TestDeleteCategoryAndSupplier(t *testing.T) {
	for _, tc := range []struct{ path, field string }{
		{"/categories", "category_id"},
		{"/suppliers", "supplier_id"},
	} {
		t.Run(tc.path, func(t *testing.T) {
			c := newClient(t)
			ref := c.mustDo(201, "POST", tc.path, `{"name":"Winter"}`)
			refPath := fmt.Sprintf("%s/%d", tc.path, num(ref["id"]))

			p := c.mustDo(201, "POST", "/products", fmt.Sprintf(
				`{"name":"Jacket","sku":"JKT-1","price":1,"stock":5,%q:%d}`, tc.field, num(ref["id"])))
			productPath := fmt.Sprintf("/products/%d", num(p["id"]))

			// Still used: refused, and the product keeps it.
			code, out := c.do("DELETE", refPath, "")
			if code != 409 {
				t.Fatalf("delete while used: got %d %v, want 409", code, out)
			}
			if msg, _ := out["error"].(string); !strings.Contains(msg, "is still used by 1 product. Move it") {
				t.Fatalf("unexpected message: %q", msg)
			}
			if got := c.mustDo(200, "GET", productPath, ""); num(got[tc.field]) != num(ref["id"]) {
				t.Fatalf("product lost its %s: %v", tc.field, got)
			}

			// Once the product is deleted, it can go.
			c.mustDo(204, "DELETE", productPath, "")
			c.mustDo(204, "DELETE", refPath, "")
			c.mustDo(404, "DELETE", refPath, "")
			if list := c.mustDo(200, "GET", tc.path, ""); num(list["total"]) != 0 {
				t.Fatalf("still listed after delete: %v", list)
			}

			// The deleted product's stock history is still there.
			history := c.mustDo(200, "GET", fmt.Sprintf("/stock/history?product_id=%d", num(p["id"])), "")
			if num(history["total"]) != 1 {
				t.Fatalf("history after delete: %v", history)
			}

			c.mustDo(400, "DELETE", tc.path+"/abc", "")
		})
	}
}
