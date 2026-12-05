// Package cache keeps a local SQLite snapshot of decks and cards, with an
// FTS5 index for search. The Mochi API can neither search nor list changes,
// so the snapshot is rebuilt by full sweeps.
package cache

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/kevintram/mochicli/internal/mochi"
	_ "modernc.org/sqlite"
)

// ErrNoCache means the cache file does not exist yet.
var ErrNoCache = errors.New("no local cache; run `mochicli sync`")

const schema = `
CREATE TABLE meta (key TEXT PRIMARY KEY, value TEXT NOT NULL);
CREATE TABLE decks (id TEXT PRIMARY KEY, json TEXT NOT NULL);
CREATE TABLE cards (id TEXT PRIMARY KEY, deck_id TEXT NOT NULL, json TEXT NOT NULL);
CREATE INDEX cards_deck ON cards (deck_id);
CREATE VIRTUAL TABLE cards_fts USING fts5 (id UNINDEXED, name, content, fields, tags);
`

// Cache is an open snapshot.
type Cache struct {
	db   *sql.DB
	path string
}

// Open opens an existing cache.
func Open(path string) (*Cache, error) {
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		return nil, ErrNoCache
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	return &Cache{db: db, path: path}, nil
}

// Close closes the database.
func (c *Cache) Close() error { return c.db.Close() }

// Build writes a complete new snapshot and atomically replaces the file at
// path. An existing cache is untouched unless the build succeeds.
func Build(path string, decks []mochi.Deck, cards []mochi.Card, syncedAt time.Time) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".*.tmp")
	if err != nil {
		return err
	}
	tmp := f.Name()
	f.Close()
	db, err := sql.Open("sqlite", tmp)
	if err != nil {
		return err
	}
	db.SetMaxOpenConns(1)
	err = func() error {
		if _, err := db.Exec(schema); err != nil {
			return fmt.Errorf("cache: creating schema: %w", err)
		}
		tx, err := db.Begin()
		if err != nil {
			return err
		}
		defer tx.Rollback()
		for _, d := range decks {
			if err := putDeck(tx, d); err != nil {
				return err
			}
		}
		for _, card := range cards {
			if err := putCard(tx, card); err != nil {
				return err
			}
		}
		if err := setSyncedAt(tx, syncedAt); err != nil {
			return err
		}
		return tx.Commit()
	}()
	if cerr := db.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, path)
}

// PutCard inserts or replaces one card, as after a write.
func (c *Cache) PutCard(card mochi.Card) error {
	tx, err := c.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := putCard(tx, card); err != nil {
		return err
	}
	return tx.Commit()
}

// PutDeck inserts or replaces one deck, as after a write.
func (c *Cache) PutDeck(d mochi.Deck) error {
	tx, err := c.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := putDeck(tx, d); err != nil {
		return err
	}
	return tx.Commit()
}

// SyncedAt is when the last full sync finished.
func (c *Cache) SyncedAt() (time.Time, error) {
	var s string
	if err := c.db.QueryRow(`SELECT value FROM meta WHERE key = 'synced_at'`).Scan(&s); err != nil {
		return time.Time{}, err
	}
	return time.Parse(time.RFC3339Nano, s)
}

// Decks returns every cached deck.
func (c *Cache) Decks() ([]mochi.Deck, error) {
	rows, err := c.db.Query(`SELECT json FROM decks ORDER BY id`)
	if err != nil {
		return nil, err
	}
	return scan[mochi.Deck](rows)
}

// Cards returns the cached cards of the given decks, or all cards when
// deckIDs is empty.
func (c *Cache) Cards(deckIDs []string) ([]mochi.Card, error) {
	q, args := `SELECT json FROM cards`, []any{}
	if len(deckIDs) > 0 {
		q += ` WHERE deck_id IN (` + placeholders(len(deckIDs)) + `)`
		for _, id := range deckIDs {
			args = append(args, id)
		}
	}
	rows, err := c.db.Query(q+` ORDER BY id`, args...)
	if err != nil {
		return nil, err
	}
	return scan[mochi.Card](rows)
}

// Search runs a full-text query over name, content, template fields and
// tags. Every word must match, as a prefix. Results are best match first.
func (c *Cache) Search(query string, deckIDs []string) ([]mochi.Card, error) {
	match := ftsQuery(query)
	if match == "" {
		return nil, errors.New("empty search query")
	}
	q := `SELECT c.json FROM cards_fts f JOIN cards c ON c.id = f.id WHERE cards_fts MATCH ?`
	args := []any{match}
	if len(deckIDs) > 0 {
		q += ` AND c.deck_id IN (` + placeholders(len(deckIDs)) + `)`
		for _, id := range deckIDs {
			args = append(args, id)
		}
	}
	rows, err := c.db.Query(q+` ORDER BY rank`, args...)
	if err != nil {
		return nil, fmt.Errorf("cache: search: %w", err)
	}
	return scan[mochi.Card](rows)
}

// ftsQuery turns free text into an FTS5 query: each word becomes a quoted
// prefix term, so user input cannot inject FTS syntax.
func ftsQuery(s string) string {
	var terms []string
	for _, w := range strings.Fields(s) {
		w = strings.ReplaceAll(w, `"`, `""`)
		terms = append(terms, `"`+w+`"*`)
	}
	return strings.Join(terms, " ")
}

func putDeck(tx *sql.Tx, d mochi.Deck) error {
	b, err := json.Marshal(d)
	if err != nil {
		return err
	}
	_, err = tx.Exec(`INSERT OR REPLACE INTO decks (id, json) VALUES (?, ?)`, d.ID, string(b))
	return err
}

func putCard(tx *sql.Tx, card mochi.Card) error {
	b, err := json.Marshal(card)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(`INSERT OR REPLACE INTO cards (id, deck_id, json) VALUES (?, ?, ?)`, card.ID, card.DeckID, string(b)); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM cards_fts WHERE id = ?`, card.ID); err != nil {
		return err
	}
	_, err = tx.Exec(`INSERT INTO cards_fts (id, name, content, fields, tags) VALUES (?, ?, ?, ?, ?)`,
		card.ID, card.Name, card.Content, fieldText(card.Fields), strings.Join(card.Tags, " "))
	return err
}

func fieldText(fields map[string]mochi.Field) string {
	keys := make([]string, 0, len(fields))
	for k := range fields {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	vals := make([]string, 0, len(keys))
	for _, k := range keys {
		vals = append(vals, fields[k].Value)
	}
	return strings.Join(vals, "\n")
}

func setSyncedAt(tx *sql.Tx, t time.Time) error {
	_, err := tx.Exec(`INSERT OR REPLACE INTO meta (key, value) VALUES ('synced_at', ?)`, t.UTC().Format(time.RFC3339Nano))
	return err
}

func scan[T any](rows *sql.Rows) ([]T, error) {
	defer rows.Close()
	var out []T
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			return nil, err
		}
		var v T
		if err := json.Unmarshal([]byte(s), &v); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

func placeholders(n int) string {
	return strings.TrimSuffix(strings.Repeat("?,", n), ",")
}
