// Package bills reads a photo or PDF of a purchase bill with an AI model
// (Claude or Google Gemini) and returns the line items on it.
package bills

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/anthropics/anthropic-sdk-go/v2"
	"github.com/anthropics/anthropic-sdk-go/v2/option"
)

// Item is one line on the bill.
type Item struct {
	Name      string  `json:"name"`
	SKU       string  `json:"sku"`        // "" when the bill doesn't print one
	Quantity  int     `json:"quantity"`   // units bought
	UnitPrice float64 `json:"unit_price"` // price of one unit, 0 if unreadable
}

// Bill is what Claude read from the document.
type Bill struct {
	Supplier string `json:"supplier"` // seller's name, "" if not shown
	Items    []Item `json:"items"`
}

// ErrNotABill means the file didn't look like a bill, or Claude declined it.
var ErrNotABill = errors.New("could not read any items from this file")

// SupportedTypes are the file types Claude can read.
var SupportedTypes = map[string]bool{
	"image/jpeg": true, "image/png": true, "image/gif": true, "image/webp": true,
	"application/pdf": true,
}

// Reader reads a bill. data is the file, mediaType one of SupportedTypes.
type Reader interface {
	Read(ctx context.Context, data []byte, mediaType string) (Bill, error)
}

// ClaudeReader reads bills with Claude (paid, most accurate).
type ClaudeReader struct {
	client anthropic.Client
	model  string
}

func NewClaudeReader(apiKey, model string) *ClaudeReader {
	return &ClaudeReader{client: anthropic.NewClient(option.WithAPIKey(apiKey)), model: model}
}

const prompt = `This is a purchase bill or invoice. List every product line on it.

For each line:
- name: the product name as printed, cleaned of stray codes.
- sku: the product code/SKU/item code if printed for that line, otherwise "".
- quantity: number of units bought, as a whole number.
- unit_price: price of one unit before tax. If only a line total is shown, divide it by the quantity. Use 0 if you cannot read it.

supplier: the seller's business name, or "" if not shown.
Skip taxes, discounts, shipping, subtotals and totals: they are not products.
If the document is not a bill, return an empty items list.`

// The JSON shape Claude must answer in (structured outputs).
var schema = map[string]any{
	"type": "object",
	"properties": map[string]any{
		"supplier": map[string]any{"type": "string"},
		"items": map[string]any{
			"type": "array",
			"items": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"name":       map[string]any{"type": "string"},
					"sku":        map[string]any{"type": "string"},
					"quantity":   map[string]any{"type": "integer"},
					"unit_price": map[string]any{"type": "number"},
				},
				"required":             []string{"name", "sku", "quantity", "unit_price"},
				"additionalProperties": false,
			},
		},
	},
	"required":             []string{"supplier", "items"},
	"additionalProperties": false,
}

// Read sends the file to Claude and returns the items it found.
func (r *ClaudeReader) Read(ctx context.Context, data []byte, mediaType string) (Bill, error) {
	encoded := base64.StdEncoding.EncodeToString(data)
	var file anthropic.ContentBlockParamUnion
	if mediaType == "application/pdf" {
		file = anthropic.NewDocumentBlock(anthropic.Base64PDFSourceParam{Data: encoded})
	} else {
		file = anthropic.NewImageBlockBase64(mediaType, encoded)
	}

	resp, err := r.client.Messages.New(ctx, anthropic.MessageNewParams{
		Model:     r.model,
		MaxTokens: 16000,
		OutputConfig: anthropic.OutputConfigParam{
			Effort: anthropic.OutputConfigEffortMedium,
			Format: anthropic.JSONOutputFormatParam{Schema: schema},
		},
		Messages: []anthropic.MessageParam{
			anthropic.NewUserMessage(file, anthropic.NewTextBlock(prompt)),
		},
	})
	if err != nil {
		return Bill{}, fmt.Errorf("calling Claude: %w", err)
	}
	if resp.StopReason == anthropic.StopReasonRefusal {
		return Bill{}, ErrNotABill
	}
	if resp.StopReason == anthropic.StopReasonMaxTokens {
		return Bill{}, errors.New("the bill has too many lines to read in one go")
	}

	var bill Bill
	for _, block := range resp.Content {
		if text, ok := block.AsAny().(anthropic.TextBlock); ok {
			if err := json.Unmarshal([]byte(text.Text), &bill); err != nil {
				return Bill{}, fmt.Errorf("reading Claude's answer: %w", err)
			}
			break
		}
	}
	return clean(bill)
}

// clean drops lines that can't become stock and fails if none are left.
func clean(bill Bill) (Bill, error) {
	// Drop lines that can't become stock.
	items := bill.Items[:0]
	for _, it := range bill.Items {
		if it.Name != "" && it.Quantity > 0 {
			if it.UnitPrice < 0 {
				it.UnitPrice = 0
			}
			items = append(items, it)
		}
	}
	bill.Items = items
	if len(bill.Items) == 0 {
		return Bill{}, ErrNotABill
	}
	return bill, nil
}
