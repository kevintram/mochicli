package mochi

import (
	"context"
	"net/http"
	"net/url"
	"time"
)

// ListDecks returns every deck, including archived and trashed ones.
func (c *Client) ListDecks(ctx context.Context) ([]Deck, error) {
	return listAll[Deck](ctx, c, "decks/", nil)
}

// GetDeck returns one deck, with CardCount set.
func (c *Client) GetDeck(ctx context.Context, id string) (*Deck, error) {
	var d Deck
	err := c.do(ctx, request{method: http.MethodGet, path: "decks/" + url.PathEscape(id)}, &d)
	return &d, err
}

// CreateDeck creates a deck. parentID may be empty for a top-level deck.
func (c *Client) CreateDeck(ctx context.Context, name, parentID string) (*Deck, error) {
	body := map[string]any{"name": name}
	if parentID != "" {
		body["parent-id"] = parentID
	}
	var d Deck
	err := c.do(ctx, request{method: http.MethodPost, path: "decks/", body: body}, &d)
	return &d, err
}

// UpdateDeck sets the given attributes on a deck.
func (c *Client) UpdateDeck(ctx context.Context, id string, attrs map[string]any) (*Deck, error) {
	var d Deck
	err := c.do(ctx, request{method: http.MethodPost, path: "decks/" + url.PathEscape(id), body: attrs}, &d)
	return &d, err
}

// TrashDeck trashes a deck. The API cannot restore it; that is done in the
// Mochi app.
func (c *Client) TrashDeck(ctx context.Context, id string, at time.Time) (*Deck, error) {
	return c.UpdateDeck(ctx, id, map[string]any{"trashed?": at.UTC().Format("2006-01-02T15:04:05.000Z")})
}

// ListCards returns every card in a deck, or every card in the account when
// deckID is empty. Nested decks are not included.
func (c *Client) ListCards(ctx context.Context, deckID string) ([]Card, error) {
	q := url.Values{}
	if deckID != "" {
		q.Set("deck-id", deckID)
	}
	return listAll[Card](ctx, c, "cards/", q)
}

// GetCard returns one card.
func (c *Client) GetCard(ctx context.Context, id string) (*Card, error) {
	var card Card
	err := c.do(ctx, request{method: http.MethodGet, path: "cards/" + url.PathEscape(id)}, &card)
	return &card, err
}

// CreateCard creates one card.
func (c *Client) CreateCard(ctx context.Context, nc NewCard) (*Card, error) {
	var card Card
	err := c.do(ctx, request{method: http.MethodPost, path: "cards/", body: nc}, &card)
	return &card, err
}

// UpdateCard sets the given attributes on a card and returns the new record.
func (c *Client) UpdateCard(ctx context.Context, id string, attrs map[string]any) (*Card, error) {
	var card Card
	err := c.do(ctx, request{method: http.MethodPost, path: "cards/" + url.PathEscape(id), body: attrs}, &card)
	return &card, err
}

// ListTemplates returns every template.
func (c *Client) ListTemplates(ctx context.Context) ([]Template, error) {
	return listAll[Template](ctx, c, "templates/", nil)
}

// GetTemplate returns one template.
func (c *Client) GetTemplate(ctx context.Context, id string) (*Template, error) {
	var t Template
	err := c.do(ctx, request{method: http.MethodGet, path: "templates/" + url.PathEscape(id)}, &t)
	return &t, err
}

// CreateTemplate creates a template. The API has no template update or
// delete.
func (c *Client) CreateTemplate(ctx context.Context, t Template) (*Template, error) {
	var out Template
	err := c.do(ctx, request{method: http.MethodPost, path: "templates/", body: t}, &out)
	return &out, err
}

// Due returns the cards due on date (today when zero), in one deck or all.
func (c *Client) Due(ctx context.Context, deckID string, date time.Time) ([]Card, error) {
	path := "due/"
	if deckID != "" {
		path = "due/" + url.PathEscape(deckID)
	}
	q := url.Values{}
	if !date.IsZero() {
		q.Set("date", date.UTC().Format(time.RFC3339))
	}
	var v struct {
		Cards []Card `json:"cards"`
	}
	err := c.do(ctx, request{method: http.MethodGet, path: path, query: q}, &v)
	return v.Cards, err
}

// AddAttachment uploads data as an attachment on a card.
func (c *Client) AddAttachment(ctx context.Context, cardID, filename string, data []byte) (*Attachment, error) {
	var a Attachment
	err := c.do(ctx, request{
		method: http.MethodPost,
		path:   "cards/" + url.PathEscape(cardID) + "/attachments/" + url.PathEscape(filename),
		body:   &multipartBody{field: "file", filename: filename, data: data},
	}, &a)
	return &a, err
}

// DeleteAttachment permanently removes an attachment from a card.
func (c *Client) DeleteAttachment(ctx context.Context, cardID, filename string) error {
	err := c.do(ctx, request{
		method: http.MethodDelete,
		path:   "cards/" + url.PathEscape(cardID) + "/attachments/" + url.PathEscape(filename),
	}, nil)
	return err
}
