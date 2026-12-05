package mochi

import "time"

// Date is the API's timestamp wrapper: {"date": "2026-12-05T04:13:06.036Z"}.
type Date struct {
	Date time.Time `json:"date"`
}

// Deck is a deck record. CardCount is only set by GetDeck.
type Deck struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	ParentID  string `json:"parent-id,omitempty"`
	Archived  bool   `json:"archived?,omitempty"`
	Trashed   *Date  `json:"trashed?,omitempty"`
	Sort      int    `json:"sort,omitempty"`
	CardCount *int   `json:"card-count,omitempty"`
}

// Field is a template field value on a card.
type Field struct {
	ID    string `json:"id"`
	Value string `json:"value"`
}

// Review is one entry of a card's review history. Duration is missing on
// older reviews.
type Review struct {
	Date       *Date    `json:"date"`
	Due        *Date    `json:"due"`
	Interval   *float64 `json:"interval,omitempty"`
	Remembered bool     `json:"remembered?"`
	Duration   *float64 `json:"duration,omitempty"`
}

// Card is a card record. Name is derived by the server from the first line
// of Content and cannot be set. Tags is read-only: the union of ManualTags
// and inline #tags.
type Card struct {
	ID         string           `json:"id"`
	Name       string           `json:"name"`
	Content    string           `json:"content"`
	DeckID     string           `json:"deck-id"`
	TemplateID *string          `json:"template-id"`
	Fields     map[string]Field `json:"fields,omitempty"`
	Tags       []string         `json:"tags"`
	ManualTags []string         `json:"manual-tags,omitempty"`
	Archived   bool             `json:"archived?,omitempty"`
	Trashed    *Date            `json:"trashed?,omitempty"`
	New        bool             `json:"new?"`
	Pos        string           `json:"pos,omitempty"`
	References []string         `json:"references,omitempty"`
	Reviews    []Review         `json:"reviews,omitempty"`
	CreatedAt  *Date            `json:"created-at,omitempty"`
	UpdatedAt  *Date            `json:"updated-at,omitempty"`
}

// TemplateField describes one field of a template.
type TemplateField struct {
	ID      string         `json:"id"`
	Name    string         `json:"name"`
	Pos     string         `json:"pos,omitempty"`
	Options map[string]any `json:"options,omitempty"`
}

// Template is a card template.
type Template struct {
	ID      string                   `json:"id"`
	Name    string                   `json:"name"`
	Content string                   `json:"content"`
	Pos     string                   `json:"pos,omitempty"`
	Fields  map[string]TemplateField `json:"fields"`
	Style   map[string]any           `json:"style,omitempty"`
}

// Attachment is the response to an attachment upload.
type Attachment struct {
	FileName string `json:"file-name"`
	Size     int64  `json:"size"`
	Type     string `json:"type"`
}

// NewCard is the body of a card create request.
type NewCard struct {
	Content    string           `json:"content"`
	DeckID     string           `json:"deck-id"`
	TemplateID string           `json:"template-id,omitempty"`
	Fields     map[string]Field `json:"fields,omitempty"`
	ManualTags []string         `json:"manual-tags,omitempty"`
}
