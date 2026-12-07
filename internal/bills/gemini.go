package bills

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"
)

// GeminiReader reads bills with Google Gemini, which has a free tier
// (an API key from https://aistudio.google.com, no card needed).
//
// On the free tier Google may use what you send to improve its products,
// so bills with sensitive details are better read with the paid tier or Claude.
type GeminiReader struct {
	apiKey  string
	model   string
	baseURL string // changed in tests
	http    *http.Client
}

func NewGeminiReader(apiKey, model string) *GeminiReader {
	return &GeminiReader{
		apiKey:  apiKey,
		model:   model,
		baseURL: "https://generativelanguage.googleapis.com/v1beta",
		http:    &http.Client{Timeout: 2 * time.Minute},
	}
}

// Gemini's schema format (an OpenAPI subset, upper-case type names).
var geminiSchema = map[string]any{
	"type": "OBJECT",
	"properties": map[string]any{
		"supplier": map[string]any{"type": "STRING"},
		"items": map[string]any{
			"type": "ARRAY",
			"items": map[string]any{
				"type": "OBJECT",
				"properties": map[string]any{
					"name":       map[string]any{"type": "STRING"},
					"sku":        map[string]any{"type": "STRING"},
					"quantity":   map[string]any{"type": "INTEGER"},
					"unit_price": map[string]any{"type": "NUMBER"},
				},
				"required": []string{"name", "sku", "quantity", "unit_price"},
			},
		},
	},
	"required": []string{"supplier", "items"},
}

type geminiResponse struct {
	Candidates []struct {
		Content struct {
			Parts []struct {
				Text string `json:"text"`
			} `json:"parts"`
		} `json:"content"`
		FinishReason string `json:"finishReason"`
	} `json:"candidates"`
	Error *struct {
		Message string `json:"message"`
	} `json:"error"`
}

func (r *GeminiReader) Read(ctx context.Context, data []byte, mediaType string) (Bill, error) {
	body, _ := json.Marshal(map[string]any{
		"contents": []any{map[string]any{
			"parts": []any{
				map[string]any{"inline_data": map[string]any{
					"mime_type": mediaType,
					"data":      base64.StdEncoding.EncodeToString(data),
				}},
				map[string]any{"text": prompt},
			},
		}},
		"generationConfig": map[string]any{
			"responseMimeType": "application/json",
			"responseSchema":   geminiSchema,
			"temperature":      0,
		},
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		fmt.Sprintf("%s/models/%s:generateContent", r.baseURL, r.model), bytes.NewReader(body))
	if err != nil {
		return Bill{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("x-goog-api-key", r.apiKey) // in a header, so it never appears in logged URLs

	res, err := r.http.Do(req)
	if err != nil {
		return Bill{}, fmt.Errorf("calling Gemini: %w", err)
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, 5<<20))
	if err != nil {
		return Bill{}, fmt.Errorf("reading Gemini's answer: %w", err)
	}
	var out geminiResponse
	if err := json.Unmarshal(raw, &out); err != nil {
		return Bill{}, fmt.Errorf("Gemini returned %s: %.200s", res.Status, raw)
	}
	if res.StatusCode != http.StatusOK {
		msg := res.Status
		if out.Error != nil {
			msg = out.Error.Message
		}
		if res.StatusCode == http.StatusTooManyRequests {
			return Bill{}, fmt.Errorf("Gemini free-tier limit reached: %s", msg)
		}
		return Bill{}, fmt.Errorf("Gemini error: %s", msg)
	}
	if len(out.Candidates) == 0 || len(out.Candidates[0].Content.Parts) == 0 {
		return Bill{}, ErrNotABill // blocked by safety filters, or empty
	}
	switch out.Candidates[0].FinishReason {
	case "MAX_TOKENS":
		return Bill{}, errors.New("the bill has too many lines to read in one go")
	case "SAFETY", "RECITATION", "PROHIBITED_CONTENT":
		return Bill{}, ErrNotABill
	}

	var bill Bill
	if err := json.Unmarshal([]byte(out.Candidates[0].Content.Parts[0].Text), &bill); err != nil {
		return Bill{}, fmt.Errorf("reading Gemini's answer: %w", err)
	}
	return clean(bill)
}
