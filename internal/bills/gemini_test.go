package bills

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

// A fake Gemini server checks the request we send and answers like the real one.
func TestGeminiReader(t *testing.T) {
	answer := `{"supplier":"Acme Traders","items":[
		{"name":"Keyboard","sku":"KB-001","quantity":10,"unit_price":950.5},
		{"name":"GST 18%","sku":"","quantity":0,"unit_price":0}]}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/models/test-model:generateContent" || r.Header.Get("x-goog-api-key") != "k" {
			t.Errorf("request to %s, key %q", r.URL.Path, r.Header.Get("x-goog-api-key"))
		}
		var body map[string]any
		raw, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(raw, &body); err != nil || body["generationConfig"] == nil {
			t.Errorf("bad body: %s", raw)
		}
		resp := map[string]any{"candidates": []any{map[string]any{
			"finishReason": "STOP",
			"content":      map[string]any{"parts": []any{map[string]any{"text": answer}}},
		}}}
		json.NewEncoder(w).Encode(resp)
	}))
	defer srv.Close()

	r := NewGeminiReader("k", "test-model")
	r.baseURL = srv.URL
	bill, err := r.Read(context.Background(), []byte("fake image"), "image/png")
	if err != nil {
		t.Fatal(err)
	}
	// The tax line has quantity 0, so it is dropped.
	if bill.Supplier != "Acme Traders" || len(bill.Items) != 1 || bill.Items[0].Quantity != 10 || bill.Items[0].UnitPrice != 950.5 {
		t.Fatalf("bill = %+v", bill)
	}

	// Rate limit errors are reported, not hidden.
	srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
		w.Write([]byte(`{"error":{"message":"quota exceeded"}}`))
	})
	if _, err := r.Read(context.Background(), []byte("x"), "image/png"); err == nil || errors.Is(err, ErrNotABill) {
		t.Fatalf("429: err = %v", err)
	}
}
