package app

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"github.com/kevintram/mochicli/internal/mochi"
	"github.com/kevintram/mochicli/internal/output"
	"github.com/kevintram/mochicli/internal/writelog"
)

// trashDeckName is the trashed holding deck that emulates card trash. The
// API cannot trash a single card (see docs/api-notes.md).
const trashDeckName = "mochicli trash"

func cardsList(c *Ctx) error {
	var cards []mochi.Card
	var t *deckTree
	if ref := c.P.Get("deck"); ref != "" {
		var err error
		if t, err = c.liveTree(); err != nil {
			return err
		}
		d, err := t.resolve(ref)
		if err != nil {
			return err
		}
		ids := []string{d.ID}
		if c.P.Has("recursive") {
			ids = t.subtree(d.ID)
		}
		cl, _ := c.Client()
		for _, id := range ids {
			cs, err := cl.ListCards(c.Context, id)
			if err != nil {
				return err
			}
			cards = append(cards, cs...)
		}
	} else {
		if c.P.Has("recursive") {
			return usageErr("--recursive needs --deck")
		}
		db, err := c.cache()
		if err != nil {
			return err
		}
		defer db.Close()
		decks, err := db.Decks()
		if err != nil {
			return err
		}
		t = newDeckTree(decks)
		if cards, err = db.Cards(nil); err != nil {
			return err
		}
	}
	cards = visible(cards, t, c.P.Has("all"))
	if tag := c.P.Get("tag"); tag != "" {
		kept := cards[:0]
		for _, card := range cards {
			if hasTag(card, tag) {
				kept = append(kept, card)
			}
		}
		cards = kept
	}
	return output.WriteList(c.Stdout, c.Format, c.Fields, cardRows(cards, t))
}

func cardsShow(c *Ctx) error {
	card, err := c.fetchCard(c.P.Args[0])
	if err != nil {
		return err
	}
	t, err := c.liveTree()
	if err != nil {
		return err
	}
	return output.WriteOne(c.Stdout, c.Format, c.Fields, cardRow(*card, t))
}

func cardsCat(c *Ctx) error {
	card, err := c.fetchCard(c.P.Args[0])
	if err != nil {
		return err
	}
	format := c.P.Get("format")
	if format != "" && format != "json" {
		return usageErr("cat supports --format json only")
	}
	if format == "json" {
		fields := map[string]string{}
		for k, f := range card.Fields {
			fields[k] = f.Value
		}
		return output.WriteJSON(c.Stdout, map[string]any{
			"id": card.ID, "content": card.Content, "fields": fields, "hash": cardHash(card),
		})
	}
	text := card.Content
	if id := c.P.Get("field"); id != "" {
		f, ok := card.Fields[id]
		if !ok {
			return bizErr("not_found", "card %s has no field %q", card.ID, id)
		}
		text = f.Value
	}
	_, err = io.WriteString(c.Stdout, text)
	if err == nil && text != "" && !strings.HasSuffix(text, "\n") {
		_, err = io.WriteString(c.Stdout, "\n")
	}
	return err
}

// parseFieldFlags turns repeated --field id=value flags into fields.
func parseFieldFlags(vals []string, text func(string) string) (map[string]mochi.Field, error) {
	if len(vals) == 0 {
		return nil, nil
	}
	fields := map[string]mochi.Field{}
	for _, v := range vals {
		id, val, ok := strings.Cut(v, "=")
		if !ok || id == "" {
			return nil, usageErr("--field takes <field-id>=<value>, got %q", v)
		}
		fields[id] = mochi.Field{ID: id, Value: text(val)}
	}
	return fields, nil
}

func normalizeTags(tags []string) []string {
	var out []string
	for _, t := range tags {
		if t = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(t), "#")); t != "" {
			out = append(out, t)
		}
	}
	return out
}

func (c *Ctx) deckRefOrDefault() (string, error) {
	if ref := c.P.Get("deck"); ref != "" {
		return ref, nil
	}
	cfg, err := c.Config()
	if err != nil {
		return "", err
	}
	if cfg.DefaultDeck == "" {
		return "", usageErr("pass --deck, or set default_deck in the config file")
	}
	return cfg.DefaultDeck, nil
}

func cardsCreate(c *Ctx) error {
	if c.P.Has("batch") {
		return cardsCreateBatch(c)
	}
	ref, err := c.deckRefOrDefault()
	if err != nil {
		return err
	}
	t, err := c.liveTree()
	if err != nil {
		return err
	}
	d, err := t.resolve(ref)
	if err != nil {
		return err
	}
	fields, err := parseFieldFlags(c.P.All("field"), c.text)
	if err != nil {
		return err
	}
	content := ""
	if c.P.Has("content") || fields == nil {
		if content, err = c.content(); err != nil {
			return err
		}
	}
	nc := mochi.NewCard{Content: content, DeckID: d.ID, TemplateID: c.P.Get("template"), Fields: fields, ManualTags: normalizeTags(c.P.All("tag"))}
	if strings.TrimSpace(nc.Content) == "" && len(nc.Fields) == 0 {
		return usageErr("card content is empty")
	}
	cl, _ := c.Client()
	var created *mochi.Card
	err = c.write(plan{Op: "cards create", Method: "POST", Path: "cards/", Request: nc}, nil, func() (any, error) {
		card, err := cl.CreateCard(c.Context, nc)
		created = card
		return card, err
	})
	if err != nil || created == nil || c.MCP {
		return err
	}
	fmt.Fprintln(c.Stdout, created.ID)
	return nil
}

// batchInput is one JSON line of `cards create --batch`.
type batchInput struct {
	Deck     string            `json:"deck"`
	Content  string            `json:"content"`
	Template string            `json:"template"`
	Fields   map[string]string `json:"fields"`
	Tags     []string          `json:"tags"`
}

var batchTable = &output.Table{
	Fields:  []string{"index", "status", "id", "error"},
	Default: []string{"index", "status", "id", "error"},
}

func cardsCreateBatch(c *Ctx) error {
	t, err := c.liveTree()
	if err != nil {
		return err
	}
	defaultRef := c.P.Get("deck")
	if defaultRef == "" {
		if cfg, err := c.Config(); err == nil {
			defaultRef = cfg.DefaultDeck
		}
	}
	var cards []mochi.NewCard
	sc := bufio.NewScanner(c.Stdin)
	sc.Buffer(make([]byte, 1<<20), 16<<20)
	for line := 1; sc.Scan(); line++ {
		raw := bytes.TrimSpace(sc.Bytes())
		if len(raw) == 0 {
			continue
		}
		var in batchInput
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&in); err != nil {
			return usageErr("stdin line %d: %v", line, err)
		}
		ref := in.Deck
		if ref == "" {
			ref = defaultRef
		}
		if ref == "" {
			return usageErr("stdin line %d: no deck; set \"deck\" or pass --deck", line)
		}
		d, err := t.resolve(ref)
		if err != nil {
			return fmt.Errorf("stdin line %d: %w", line, err)
		}
		nc := mochi.NewCard{Content: in.Content, DeckID: d.ID, TemplateID: in.Template, ManualTags: normalizeTags(in.Tags)}
		for id, v := range in.Fields {
			if nc.Fields == nil {
				nc.Fields = map[string]mochi.Field{}
			}
			nc.Fields[id] = mochi.Field{ID: id, Value: v}
		}
		if strings.TrimSpace(nc.Content) == "" && len(nc.Fields) == 0 {
			return usageErr("stdin line %d: card content is empty", line)
		}
		cards = append(cards, nc)
	}
	if err := sc.Err(); err != nil {
		return err
	}
	if len(cards) == 0 {
		return usageErr("no cards on stdin; expected one JSON object per line")
	}
	if len(cards) > confirmThreshold && !c.P.Has("yes") && !c.P.Has("dry-run") {
		return bizErr("validation", "this creates %d cards; pass --yes to confirm more than %d", len(cards), confirmThreshold)
	}
	if c.P.Has("dry-run") {
		plans := make([]plan, 0, len(cards))
		for _, nc := range cards {
			plans = append(plans, plan{Op: "cards create", Method: "POST", Path: "cards/", Request: nc})
		}
		return output.WriteJSON(c.Stdout, plans)
	}
	format := output.TSV
	if s := c.P.Get("format"); s != "" {
		if format, err = output.ParseFormat(s); err != nil {
			return usageErr("%v", err)
		}
	}
	// The API has no batch endpoint (see docs/api-notes.md), so cards are
	// created one request at a time and every outcome is reported.
	cl, _ := c.Client()
	rows := make([]output.Row, 0, len(cards))
	failed := 0
	for i, nc := range cards {
		row := output.Row{"index": i, "status": "ok", "id": nil, "error": nil}
		if err := c.logWrite(plan{Op: "cards create", Method: "POST", Path: "cards/", Request: nc}, nil); err != nil {
			return err
		}
		card, err := cl.CreateCard(c.Context, nc)
		if err != nil {
			row["status"], row["error"] = "error", err.Error()
			failed++
		} else {
			row["id"] = card.ID
			c.cachePut(card)
		}
		rows = append(rows, row)
	}
	if err := output.WriteList(c.Stdout, format, batchTable.Default, rows); err != nil {
		return err
	}
	if failed > 0 {
		e := bizErr("partial", "%d of %d cards were not created", failed, len(cards))
		// The rows already carry each failure; a second JSON document
		// would break parsers.
		e.Silent = format == output.JSON
		return e
	}
	return nil
}

// updateCard applies attrs to a card read with fetchCard.
func (c *Ctx) updateCard(op string, before *mochi.Card, attrs map[string]any) error {
	cl, err := c.Client()
	if err != nil {
		return err
	}
	return c.write(plan{Op: op, ID: before.ID, Method: "POST", Path: "cards/" + before.ID, Request: attrs}, before, func() (any, error) {
		return cl.UpdateCard(c.Context, before.ID, attrs)
	})
}

func cardsAppend(c *Ctx) error {
	card, err := c.fetchCard(c.P.Args[0])
	if err != nil {
		return err
	}
	text, err := c.content()
	if err != nil {
		return err
	}
	if text == "" {
		return usageErr("nothing to append")
	}
	var next string
	if c.P.Has("prepend") {
		next = joinText(text, card.Content)
	} else {
		next = joinText(card.Content, text)
	}
	return c.updateCard("cards append", card, map[string]any{"content": next})
}

// joinText joins two pieces of Markdown with a newline unless the first
// already ends with one.
func joinText(a, b string) string {
	if a == "" || strings.HasSuffix(a, "\n") {
		return a + b
	}
	return a + "\n" + b
}

func cardsOverwrite(c *Ctx) error {
	card, err := c.fetchCard(c.P.Args[0])
	if err != nil {
		return err
	}
	text, err := c.content()
	if err != nil {
		return err
	}
	if id := c.P.Get("field"); id != "" {
		old, ok := card.Fields[id]
		if !ok {
			return bizErr("not_found", "card %s has no field %q", card.ID, id)
		}
		if err := c.checkMedia(old.Value, text); err != nil {
			return err
		}
		return c.updateCard("cards overwrite", card, map[string]any{"fields": withField(card.Fields, id, text)})
	}
	if strings.TrimSpace(text) == "" && len(card.Fields) == 0 {
		return usageErr("new content is empty; use `cards trash` to remove a card")
	}
	if err := c.checkMedia(card.Content, text); err != nil {
		return err
	}
	return c.updateCard("cards overwrite", card, map[string]any{"content": text})
}

// withField copies fields with one value replaced. The whole map is sent so
// other fields are never dropped.
func withField(fields map[string]mochi.Field, id, value string) map[string]mochi.Field {
	out := make(map[string]mochi.Field, len(fields))
	for k, v := range fields {
		out[k] = v
	}
	out[id] = mochi.Field{ID: id, Value: value}
	return out
}

func cardsMove(c *Ctx) error {
	card, err := c.fetchCard(c.P.Args[0])
	if err != nil {
		return err
	}
	t, err := c.liveTree()
	if err != nil {
		return err
	}
	d, err := t.resolve(c.P.Get("deck"))
	if err != nil {
		return err
	}
	if t.trashed(d.ID) {
		return bizErr("validation", "deck %q is trashed", t.path(d.ID))
	}
	return c.updateCard("cards move", card, map[string]any{"deck-id": d.ID})
}

func cardsArchive(archived bool) func(*Ctx) error {
	return func(c *Ctx) error {
		card, err := c.fetchCard(c.P.Args[0])
		if err != nil {
			return err
		}
		op := "cards archive"
		if !archived {
			op = "cards unarchive"
		}
		return c.updateCard(op, card, map[string]any{"archived?": archived})
	}
}

// trashDeck finds the holding deck for trashed cards, creating and
// trashing it on first use. An untrashed one, left by an interrupted
// earlier run, is adopted and trashed.
func (c *Ctx) trashDeck(t *deckTree) (string, error) {
	var found *mochi.Deck
	for _, id := range t.order {
		if d := t.byID[id]; d.Name == trashDeckName && d.ParentID == "" {
			if d.Trashed != nil {
				return d.ID, nil
			}
			found = &d
		}
	}
	cl, err := c.Client()
	if err != nil {
		return "", err
	}
	if found == nil {
		req := map[string]any{"name": trashDeckName}
		if err := c.logWrite(plan{Op: "decks create", Method: "POST", Path: "decks/", Request: req}, nil); err != nil {
			return "", err
		}
		if found, err = cl.CreateDeck(c.Context, trashDeckName, ""); err != nil {
			return "", err
		}
	}
	at := c.Now().UTC()
	req := map[string]any{"trashed?": at.Format("2006-01-02T15:04:05.000Z")}
	if err := c.logWrite(plan{Op: "decks trash", ID: found.ID, Method: "POST", Path: "decks/" + found.ID, Request: req}, found); err != nil {
		return "", err
	}
	d, err := cl.TrashDeck(c.Context, found.ID, at)
	if err != nil {
		return "", err
	}
	c.cachePut(d)
	return d.ID, nil
}

func cardsTrash(c *Ctx) error {
	card, err := c.fetchCard(c.P.Args[0])
	if err != nil {
		return err
	}
	t, err := c.liveTree()
	if err != nil {
		return err
	}
	if t.trashed(card.DeckID) {
		return bizErr("validation", "card %s is already trashed", card.ID)
	}
	if c.P.Has("dry-run") {
		return output.WriteJSON(c.Stdout, plan{Op: "cards trash", ID: card.ID, Method: "POST", Path: "cards/" + card.ID,
			Request: map[string]any{"deck-id": "<" + trashDeckName + ">"}})
	}
	trashID, err := c.trashDeck(t)
	if err != nil {
		return err
	}
	return c.updateCard("cards trash", card, map[string]any{"deck-id": trashID})
}

func cardsRestore(c *Ctx) error {
	card, err := c.fetchCard(c.P.Args[0])
	if err != nil {
		return err
	}
	t, err := c.liveTree()
	if err != nil {
		return err
	}
	if !t.trashed(card.DeckID) {
		return bizErr("validation", "card %s is not trashed", card.ID)
	}
	target := ""
	if ref := c.P.Get("deck"); ref != "" {
		d, err := t.resolve(ref)
		if err != nil {
			return err
		}
		target = d.ID
	} else {
		cfg, err := c.Config()
		if err != nil {
			return err
		}
		e, err := writelog.Last(cfg.StateDir, "cards trash", card.ID)
		if err != nil {
			return err
		}
		if e == nil {
			return bizErr("not_found", "no trash record for card %s in the write log; pass --deck", card.ID)
		}
		var before mochi.Card
		if err := json.Unmarshal(e.Before, &before); err != nil {
			return err
		}
		target = before.DeckID
	}
	if d, ok := t.byID[target]; !ok || t.trashed(d.ID) {
		return bizErr("validation", "the original deck %s is gone or trashed; pass --deck", target)
	}
	return c.updateCard("cards restore", card, map[string]any{"deck-id": target})
}

func cardsTag(add bool) func(*Ctx) error {
	return func(c *Ctx) error {
		card, err := c.fetchCard(c.P.Args[0])
		if err != nil {
			return err
		}
		tags := normalizeTags(c.P.Args[1:])
		if len(tags) == 0 {
			return usageErr("no tags given")
		}
		next := append([]string(nil), card.ManualTags...)
		for _, tag := range tags {
			i := indexFold(next, tag)
			switch {
			case add && i < 0:
				next = append(next, tag)
			case !add && i >= 0:
				next = append(next[:i], next[i+1:]...)
			}
		}
		if next == nil {
			next = []string{}
		}
		op := "cards tag add"
		if !add {
			op = "cards tag rm"
		}
		return c.updateCard(op, card, map[string]any{"manual-tags": next})
	}
}

func indexFold(list []string, s string) int {
	for i, v := range list {
		if strings.EqualFold(v, s) {
			return i
		}
	}
	return -1
}

var attachmentTable = &output.Table{
	Fields:  []string{"filename", "ref"},
	Default: []string{"filename"},
}

// cardText is a card's content and every field value.
func cardText(card *mochi.Card) string {
	text := card.Content
	for _, f := range card.Fields {
		text += "\n" + f.Value
	}
	return text
}

func attachmentsList(c *Ctx) error {
	card, err := c.fetchCard(c.P.Args[0])
	if err != nil {
		return err
	}
	text := cardText(card)
	var rows []output.Row
	seen := map[string]bool{}
	for _, ref := range mediaRef.FindAllString(text, -1) {
		if !seen[ref] {
			seen[ref] = true
			rows = append(rows, output.Row{"filename": strings.TrimPrefix(ref, "@media/"), "ref": ref})
		}
	}
	return output.WriteList(c.Stdout, c.Format, c.Fields, rows)
}

func attachmentsAdd(c *Ctx) error {
	card, err := c.fetchCard(c.P.Args[0])
	if err != nil {
		return err
	}
	name := c.P.Get("filename")
	if name == "" || strings.ContainsAny(name, "/\\") {
		return usageErr("--filename must be a plain file name")
	}
	data, err := io.ReadAll(c.Stdin)
	if err != nil {
		return err
	}
	if len(data) == 0 {
		return usageErr("no attachment data on stdin")
	}
	cl, _ := c.Client()
	var got *mochi.Attachment
	err = c.write(plan{Op: "cards attachments add", ID: card.ID, Method: "POST", Path: "cards/" + card.ID + "/attachments/" + name,
		Request: map[string]any{"filename": name, "bytes": len(data)}}, nil, func() (any, error) {
		a, err := cl.AddAttachment(c.Context, card.ID, name, data)
		got = a
		return a, err
	})
	if err != nil || got == nil || c.MCP {
		return err
	}
	fmt.Fprintln(c.Stdout, got.FileName)
	return nil
}

func attachmentsRm(c *Ctx) error {
	card, err := c.fetchCard(c.P.Args[0])
	if err != nil {
		return err
	}
	name := c.P.Args[1]
	if !c.P.Has("yes") && !c.P.Has("dry-run") {
		return bizErr("validation", "removing an attachment is permanent; pass --yes to confirm")
	}
	if refs := cardText(card); strings.Contains(refs, "@media/"+name) && !c.P.Has("force") {
		return bizErr("validation", "card %s still references @media/%s; remove the reference first, or pass --force", card.ID, name)
	}
	cl, _ := c.Client()
	return c.write(plan{Op: "cards attachments rm", ID: card.ID, Method: "DELETE", Path: "cards/" + card.ID + "/attachments/" + name}, nil, func() (any, error) {
		return nil, cl.DeleteAttachment(c.Context, card.ID, name)
	})
}
