package app

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/kevintram/mochicli/internal/cache"
	"github.com/kevintram/mochicli/internal/mochi"
	"github.com/kevintram/mochicli/internal/output"
	"github.com/kevintram/mochicli/internal/writelog"
)

func quote(s string) string { return strconv.Quote(s) }
func itoa(n int) string     { return strconv.Itoa(n) }

// text returns a text flag's value, interpreting \n, \t, \r and \\ only
// under --escapes. Escapes are opt-in because card content often holds
// LaTeX, where \theta and \neq are literal.
func (c *Ctx) text(s string) string {
	if c.P.Has("escapes") {
		return output.Unescape(s)
	}
	return s
}

// content returns --content or, when absent, all of stdin.
func (c *Ctx) content() (string, error) {
	if c.P.Has("content") {
		return c.text(c.P.Get("content")), nil
	}
	b, err := io.ReadAll(c.Stdin)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// cardHash fingerprints what a write can clobber: content, template fields
// and manual tags. --if-hash compares against it.
func cardHash(card *mochi.Card) string {
	h := sha256.New()
	h.Write([]byte(card.Content))
	keys := make([]string, 0, len(card.Fields))
	for k := range card.Fields {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		fmt.Fprintf(h, "\x00%s\x00%s", k, card.Fields[k].Value)
	}
	tags := append([]string(nil), card.ManualTags...)
	sort.Strings(tags)
	fmt.Fprintf(h, "\x01%s", strings.Join(tags, "\x00"))
	return hex.EncodeToString(h.Sum(nil))[:16]
}

// liveTree fetches every deck from the API.
func (c *Ctx) liveTree() (*deckTree, error) {
	cl, err := c.Client()
	if err != nil {
		return nil, err
	}
	decks, err := cl.ListDecks(c.Context)
	if err != nil {
		return nil, err
	}
	return newDeckTree(decks), nil
}

// cache opens the local cache, syncing first when it is missing or older
// than --max-age (or the config's max_age).
func (c *Ctx) cache() (*cache.Cache, error) {
	cfg, err := c.Config()
	if err != nil {
		return nil, err
	}
	maxAge, _ := cfg.MaxAgeDuration()
	if c.P.Has("max-age") {
		if maxAge, err = time.ParseDuration(c.P.Get("max-age")); err != nil {
			return nil, usageErr("--max-age: %v", err)
		}
	}
	db, err := cache.Open(cfg.CachePath)
	if errors.Is(err, cache.ErrNoCache) && maxAge > 0 {
		if _, err := c.fullSync(); err != nil {
			return nil, err
		}
		return cache.Open(cfg.CachePath)
	}
	if err != nil {
		return nil, err
	}
	if maxAge > 0 {
		at, err := db.SyncedAt()
		if err != nil || c.Now().Sub(at) > maxAge {
			db.Close()
			if _, err := c.fullSync(); err != nil {
				return nil, err
			}
			return cache.Open(cfg.CachePath)
		}
	}
	return db, nil
}

type syncResult struct {
	Decks    int
	Cards    int
	SyncedAt time.Time
}

// fullSync rebuilds the cache from a complete sweep of the account.
func (c *Ctx) fullSync() (syncResult, error) {
	cfg, err := c.Config()
	if err != nil {
		return syncResult{}, err
	}
	cl, err := c.Client()
	if err != nil {
		return syncResult{}, err
	}
	decks, err := cl.ListDecks(c.Context)
	if err != nil {
		return syncResult{}, err
	}
	cards, err := cl.ListCards(c.Context, "")
	if err != nil {
		return syncResult{}, err
	}
	now := c.Now().UTC()
	if err := cache.Build(cfg.CachePath, decks, cards, now); err != nil {
		return syncResult{}, err
	}
	return syncResult{Decks: len(decks), Cards: len(cards), SyncedAt: now}, nil
}

// cachePut records a written card or deck in the cache, if there is one,
// so cached reads see it at once. A failure here never fails the write: the
// next sync repairs the cache.
func (c *Ctx) cachePut(record any) {
	cfg, err := c.Config()
	if err != nil {
		return
	}
	db, err := cache.Open(cfg.CachePath)
	if err != nil {
		return
	}
	defer db.Close()
	switch r := record.(type) {
	case *mochi.Card:
		_ = db.PutCard(*r)
	case *mochi.Deck:
		_ = db.PutDeck(*r)
	}
}

// logWrite appends to the write log. It runs before the API call, so the
// prior state is on disk even if the process dies mid-write; an entry
// therefore records an attempted write.
func (c *Ctx) logWrite(p plan, before any) error {
	cfg, err := c.Config()
	if err != nil {
		return err
	}
	var raw json.RawMessage
	if before != nil {
		if raw, err = json.Marshal(before); err != nil {
			return err
		}
	}
	if err := writelog.Append(cfg.StateDir, writelog.Entry{
		Time: c.Now().UTC(), Op: p.Op, ID: p.ID, Before: raw, Request: p.Request,
	}); err != nil {
		return fmt.Errorf("not writing: the write log is unavailable: %w", err)
	}
	return nil
}

// plan is a write about to happen, as --dry-run prints it.
type plan struct {
	Op      string `json:"op"`
	ID      string `json:"id,omitempty"`
	Method  string `json:"method"`
	Path    string `json:"path"`
	Request any    `json:"request,omitempty"`
}

// write performs one write: under --dry-run it prints the plan and stops;
// otherwise it logs the write with the record's prior state, runs do,
// updates the cache, and in MCP mode prints the record do returns.
func (c *Ctx) write(p plan, before any, do func() (any, error)) error {
	if c.P.Has("dry-run") {
		return output.WriteJSON(c.Stdout, p)
	}
	if err := c.logWrite(p, before); err != nil {
		return err
	}
	result, err := do()
	if err != nil {
		return err
	}
	c.cachePut(result)
	if c.MCP && result != nil {
		return output.WriteJSON(c.Stdout, result)
	}
	return nil
}

// fetchCard reads a card fresh from the API and applies --if-hash.
func (c *Ctx) fetchCard(id string) (*mochi.Card, error) {
	cl, err := c.Client()
	if err != nil {
		return nil, err
	}
	card, err := cl.GetCard(c.Context, id)
	if err != nil {
		if mochi.IsNotFound(err) {
			return nil, bizErr("not_found", "no card with id %q", id)
		}
		return nil, err
	}
	if c.P.Has("if-hash") {
		if got, want := cardHash(card), c.P.Get("if-hash"); got != want {
			return nil, &Error{
				Code:   "conflict",
				Msg:    fmt.Sprintf("card %s changed since it was read (hash %s, expected %s); re-read it and retry", id, got, want),
				Exit:   ExitBusiness,
				Detail: map[string]string{"hash": got},
			}
		}
	}
	return card, nil
}

var mediaRef = regexp.MustCompile(`@media/[^)\s"'\]]+`)

// droppedMedia lists @media/ references in before that after no longer has.
func droppedMedia(before, after string) []string {
	have := map[string]bool{}
	for _, m := range mediaRef.FindAllString(after, -1) {
		have[m] = true
	}
	var dropped []string
	seen := map[string]bool{}
	for _, m := range mediaRef.FindAllString(before, -1) {
		if !have[m] && !seen[m] {
			seen[m] = true
			dropped = append(dropped, m)
		}
	}
	return dropped
}

func (c *Ctx) checkMedia(before, after string) error {
	if c.P.Has("force") {
		return nil
	}
	if d := droppedMedia(before, after); len(d) > 0 {
		return bizErr("validation", "this change removes attachment references %s; pass --force if that is intended", strings.Join(d, ", "))
	}
	return nil
}

func ts(d *mochi.Date) any {
	if d == nil {
		return nil
	}
	return d.Date.UTC().Format(time.RFC3339)
}

var cardTable = &output.Table{
	Fields:  []string{"id", "name", "deck_id", "deck", "tags", "manual_tags", "template_id", "archived", "trashed", "new", "reviews", "hash", "created_at", "updated_at", "content"},
	Default: []string{"id", "name", "deck", "tags"},
}

func cardRow(card mochi.Card, t *deckTree) output.Row {
	tags := card.Tags
	if tags == nil {
		tags = []string{}
	}
	manual := card.ManualTags
	if manual == nil {
		manual = []string{}
	}
	r := output.Row{
		"id": card.ID, "name": card.Name, "deck_id": card.DeckID, "deck": "",
		"tags": tags, "manual_tags": manual, "template_id": nil,
		"archived": card.Archived, "trashed": false, "new": card.New,
		"reviews": len(card.Reviews), "hash": cardHash(&card),
		"created_at": ts(card.CreatedAt), "updated_at": ts(card.UpdatedAt),
		"content": card.Content,
	}
	if card.TemplateID != nil {
		r["template_id"] = *card.TemplateID
	}
	if t != nil {
		r["deck"] = t.path(card.DeckID)
		r["trashed"] = card.Trashed != nil || t.trashed(card.DeckID)
	}
	return r
}

func cardRows(cards []mochi.Card, t *deckTree) []output.Row {
	rows := make([]output.Row, 0, len(cards))
	for _, card := range cards {
		rows = append(rows, cardRow(card, t))
	}
	return rows
}

// visible drops cards that are trashed or sit in a trashed deck, unless all.
func visible(cards []mochi.Card, t *deckTree, all bool) []mochi.Card {
	if all {
		return cards
	}
	out := cards[:0:0]
	for _, card := range cards {
		if card.Trashed == nil && !t.trashed(card.DeckID) {
			out = append(out, card)
		}
	}
	return out
}

func hasTag(card mochi.Card, tag string) bool {
	tag = strings.TrimPrefix(tag, "#")
	for _, t := range card.Tags {
		if strings.EqualFold(t, tag) {
			return true
		}
	}
	return false
}
