// Package mochitest is an in-memory fake of the Mochi API for tests. It
// enforces the real API's rules that matter to mochicli: one concurrent
// request, bookmark pagination, and keys the API refuses.
package mochitest

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/kevintram/mochicli/internal/mochi"
)

// Server is a fake Mochi API.
type Server struct {
	*httptest.Server

	mu       sync.Mutex
	Decks    map[string]*mochi.Deck
	Cards    map[string]*mochi.Card
	nextID   int
	inflight atomic.Int32

	// Throttle is how many upcoming requests get a 429.
	Throttle atomic.Int32
	// Concurrent counts requests that overlapped another one.
	Concurrent atomic.Int32
	// Requests counts every request, including throttled ones.
	Requests atomic.Int32
	// FailContent makes card creates with this exact content fail with 422.
	FailContent string
	// PageSize caps list pages, to exercise pagination.
	PageSize int
}

// New starts a fake server.
func New() *Server {
	s := &Server{Decks: map[string]*mochi.Deck{}, Cards: map[string]*mochi.Card{}, PageSize: 2}
	s.Server = httptest.NewServer(http.HandlerFunc(s.handle))
	return s
}

// Client returns a client pointed at the fake, with retries that do not
// sleep.
func (s *Server) Client() *mochi.Client {
	c := mochi.New("test-key")
	c.BaseURL = s.URL + "/api/"
	c.Sleep = func(context.Context, time.Duration) error { return nil }
	return c
}

// AddDeck adds a deck and returns its id.
func (s *Server) AddDeck(name, parent string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	id := s.id("d")
	s.Decks[id] = &mochi.Deck{ID: id, Name: name, ParentID: parent}
	return id
}

// AddCard adds a card and returns its id.
func (s *Server) AddCard(deck, content string, tags ...string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	id := s.id("c")
	s.Cards[id] = &mochi.Card{ID: id, DeckID: deck, Content: content, Name: firstLine(content), Tags: tags, ManualTags: tags}
	return id
}

func (s *Server) id(prefix string) string {
	s.nextID++
	return fmt.Sprintf("%s%04d", prefix, s.nextID)
}

func firstLine(s string) string {
	line, _, _ := strings.Cut(s, "\n")
	return strings.TrimLeft(line, "# ")
}

func (s *Server) handle(w http.ResponseWriter, r *http.Request) {
	s.Requests.Add(1)
	if s.inflight.Add(1) > 1 {
		s.Concurrent.Add(1)
	}
	defer s.inflight.Add(-1)
	// Widen the window in which an overlapping request would be seen.
	time.Sleep(time.Millisecond)

	if user, _, ok := r.BasicAuth(); !ok || user == "" {
		writeJSON(w, 401, map[string]any{"errors": []string{"unauthorized"}})
		return
	}
	if s.Throttle.Load() > 0 {
		s.Throttle.Add(-1)
		w.WriteHeader(http.StatusTooManyRequests)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	parts := strings.Split(strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/"), "/"), "/")
	var body map[string]any
	if r.Method == http.MethodPost && !strings.Contains(r.Header.Get("Content-Type"), "multipart") {
		data, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(data, &body); err != nil {
			writeJSON(w, 422, map[string]any{"errors": []string{"invalid type"}})
			return
		}
	}
	switch {
	case parts[0] == "decks" && len(parts) == 1 && r.Method == http.MethodGet:
		list(w, r, s.PageSize, s.Decks)
	case parts[0] == "decks" && len(parts) == 1 && r.Method == http.MethodPost:
		d := &mochi.Deck{ID: s.id("d"), Name: str(body["name"]), ParentID: str(body["parent-id"])}
		s.Decks[d.ID] = d
		writeJSON(w, 200, d)
	case parts[0] == "decks" && len(parts) == 2:
		d, ok := s.Decks[parts[1]]
		if !ok {
			writeJSON(w, 404, map[string]any{"errors": []string{"not found"}})
			return
		}
		if r.Method == http.MethodPost {
			if v, ok := body["trashed?"]; ok {
				t, err := time.Parse(time.RFC3339, str(v))
				if err != nil {
					writeJSON(w, 422, map[string]any{"errors": map[string][]string{"trashed?": {"Must be a date"}}})
					return
				}
				d.Trashed = &mochi.Date{Date: t}
			}
			if v, ok := body["name"]; ok {
				d.Name = str(v)
			}
			if v, ok := body["parent-id"]; ok {
				d.ParentID = str(v)
			}
			if v, ok := body["archived?"]; ok {
				d.Archived = v == true
			}
		}
		out := *d
		n := 0
		for _, c := range s.Cards {
			if c.DeckID == d.ID {
				n++
			}
		}
		out.CardCount = &n
		writeJSON(w, 200, out)
	case parts[0] == "cards" && len(parts) == 1 && r.Method == http.MethodGet:
		deck := r.URL.Query().Get("deck-id")
		m := map[string]*mochi.Card{}
		for id, c := range s.Cards {
			if deck == "" || c.DeckID == deck {
				m[id] = c
			}
		}
		list(w, r, s.PageSize, m)
	case parts[0] == "cards" && len(parts) == 1 && r.Method == http.MethodPost:
		if body["content"] == s.FailContent && s.FailContent != "" {
			writeJSON(w, 422, map[string]any{"errors": map[string][]string{"content": {"rejected by test"}}})
			return
		}
		if _, ok := s.Decks[str(body["deck-id"])]; !ok {
			writeJSON(w, 422, map[string]any{"errors": map[string][]string{"deck-id": {"deck not found"}}})
			return
		}
		c := &mochi.Card{ID: s.id("c")}
		if bad := s.applyCard(c, body); bad != "" {
			delete(s.Cards, c.ID)
			writeJSON(w, 422, map[string]any{"errors": map[string][]string{bad: {"disallowed key"}}})
			return
		}
		s.Cards[c.ID] = c
		writeJSON(w, 200, c)
	case parts[0] == "cards" && len(parts) == 2:
		c, ok := s.Cards[parts[1]]
		if !ok {
			writeJSON(w, 404, map[string]any{"errors": []string{"not found"}})
			return
		}
		if r.Method == http.MethodPost {
			next := *c
			if bad := s.applyCard(&next, body); bad != "" {
				writeJSON(w, 422, map[string]any{"errors": map[string][]string{bad: {"disallowed key"}}})
				return
			}
			next.UpdatedAt = &mochi.Date{Date: time.Now().UTC()}
			*c = next
		}
		writeJSON(w, 200, c)
	case parts[0] == "cards" && len(parts) == 4 && parts[2] == "attachments":
		if r.Method == http.MethodDelete {
			w.WriteHeader(200)
			return
		}
		writeJSON(w, 200, mochi.Attachment{FileName: parts[3], Size: 1, Type: "text/plain"})
	case parts[0] == "templates" && len(parts) == 1:
		writeJSON(w, 200, map[string]any{"docs": []any{}})
	case parts[0] == "due":
		writeJSON(w, 200, map[string]any{"cards": []any{}})
	default:
		writeJSON(w, 404, map[string]any{"errors": []string{"no route"}})
	}
}

// applyCard applies a create or update body, returning the name of a key
// the real API refuses.
func (s *Server) applyCard(c *mochi.Card, body map[string]any) string {
	for k, v := range body {
		switch k {
		case "content":
			c.Content = str(v)
			c.Name = firstLine(c.Content)
		case "deck-id":
			c.DeckID = str(v)
		case "template-id":
			t := str(v)
			c.TemplateID = &t
		case "manual-tags":
			c.ManualTags = nil
			for _, t := range v.([]any) {
				c.ManualTags = append(c.ManualTags, str(t))
			}
			c.Tags = c.ManualTags
		case "archived?":
			c.Archived = v == true
		case "fields":
			b, _ := json.Marshal(v)
			c.Fields = nil
			json.Unmarshal(b, &c.Fields)
		default:
			return k
		}
	}
	return ""
}

func list[T any](w http.ResponseWriter, r *http.Request, pageSize int, m map[string]*T) {
	ids := make([]string, 0, len(m))
	for id := range m {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	start := 0
	if b := r.URL.Query().Get("bookmark"); b != "" {
		start, _ = strconv.Atoi(b)
	}
	end := min(start+pageSize, len(ids))
	docs := []*T{}
	for _, id := range ids[min(start, len(ids)):end] {
		docs = append(docs, m[id])
	}
	writeJSON(w, 200, map[string]any{"docs": docs, "bookmark": strconv.Itoa(end)})
}

func str(v any) string {
	s, _ := v.(string)
	return s
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}
