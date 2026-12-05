package app

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/kevintram/mochicli/internal/mochi"
	"github.com/kevintram/mochicli/internal/output"
)

var templateTable = &output.Table{
	Fields:  []string{"id", "name", "fields", "content"},
	Default: []string{"id", "name", "fields"},
}

// templateFieldList renders fields as "id:Name" in position order.
func templateFieldList(t mochi.Template) []string {
	fs := make([]mochi.TemplateField, 0, len(t.Fields))
	for _, f := range t.Fields {
		fs = append(fs, f)
	}
	sort.Slice(fs, func(i, j int) bool { return fs[i].Pos < fs[j].Pos })
	out := make([]string, 0, len(fs))
	for _, f := range fs {
		out = append(out, f.ID+":"+f.Name)
	}
	return out
}

func templateRow(t mochi.Template) output.Row {
	return output.Row{"id": t.ID, "name": t.Name, "fields": templateFieldList(t), "content": t.Content}
}

func templatesList(c *Ctx) error {
	cl, err := c.Client()
	if err != nil {
		return err
	}
	ts, err := cl.ListTemplates(c.Context)
	if err != nil {
		return err
	}
	rows := make([]output.Row, 0, len(ts))
	for _, t := range ts {
		rows = append(rows, templateRow(t))
	}
	return output.WriteList(c.Stdout, c.Format, c.Fields, rows)
}

func templatesShow(c *Ctx) error {
	cl, err := c.Client()
	if err != nil {
		return err
	}
	t, err := cl.GetTemplate(c.Context, c.P.Args[0])
	if err != nil {
		if mochi.IsNotFound(err) {
			return bizErr("not_found", "no template with id %q", c.P.Args[0])
		}
		return err
	}
	return output.WriteOne(c.Stdout, c.Format, c.Fields, templateRow(*t))
}

func templatesCreate(c *Ctx) error {
	name := strings.TrimSpace(c.P.Args[0])
	if n := len([]rune(name)); n < 1 || n > 64 {
		return usageErr("template name must be 1 to 64 characters")
	}
	content, err := c.content()
	if err != nil {
		return err
	}
	fields := map[string]mochi.TemplateField{}
	for i, v := range c.P.All("field") {
		id, fname, ok := strings.Cut(v, "=")
		if !ok || id == "" || fname == "" {
			return usageErr("--field takes <field-id>=<Name>, got %q", v)
		}
		fields[id] = mochi.TemplateField{ID: id, Name: fname, Pos: string(rune('a' + i))}
	}
	if len(fields) == 0 {
		return usageErr("pass at least one --field <field-id>=<Name>")
	}
	t := mochi.Template{Name: name, Content: content, Fields: fields}
	cl, err := c.Client()
	if err != nil {
		return err
	}
	var created *mochi.Template
	err = c.write(plan{Op: "templates create", Method: "POST", Path: "templates/", Request: t}, nil, func() (any, error) {
		got, err := cl.CreateTemplate(c.Context, t)
		created = got
		return got, err
	})
	if err != nil || created == nil || c.MCP {
		return err
	}
	fmt.Fprintln(c.Stdout, created.ID)
	return nil
}

func dueRun(c *Ctx) error {
	cl, err := c.Client()
	if err != nil {
		return err
	}
	t, err := c.liveTree()
	if err != nil {
		return err
	}
	deckID := ""
	if ref := c.P.Get("deck"); ref != "" {
		d, err := t.resolve(ref)
		if err != nil {
			return err
		}
		deckID = d.ID
	}
	var date time.Time
	if s := c.P.Get("date"); s != "" {
		if date, err = time.Parse("2006-01-02", s); err != nil {
			return usageErr("--date takes YYYY-MM-DD")
		}
	}
	cards, err := cl.Due(c.Context, deckID, date)
	if err != nil {
		return err
	}
	return output.WriteList(c.Stdout, c.Format, c.Fields, cardRows(visible(cards, t, false), t))
}

var syncTable = &output.Table{
	Fields:  []string{"decks", "cards", "synced_at"},
	Default: []string{"decks", "cards", "synced_at"},
}

func syncRun(c *Ctx) error {
	res, err := c.fullSync()
	if err != nil {
		return err
	}
	return output.WriteOne(c.Stdout, c.Format, c.Fields, output.Row{
		"decks": res.Decks, "cards": res.Cards, "synced_at": res.SyncedAt.Format(time.RFC3339),
	})
}

func searchRun(c *Ctx) error {
	query := strings.Join(c.P.Args, " ")
	if c.P.Has("live") {
		ref := c.P.Get("deck")
		if ref == "" {
			return usageErr("--live needs --deck: a live search fetches every card in scope")
		}
		t, err := c.liveTree()
		if err != nil {
			return err
		}
		d, err := t.resolve(ref)
		if err != nil {
			return err
		}
		cl, _ := c.Client()
		var hits []mochi.Card
		for _, id := range t.subtree(d.ID) {
			cs, err := cl.ListCards(c.Context, id)
			if err != nil {
				return err
			}
			for _, card := range cs {
				if liveMatch(card, query) {
					hits = append(hits, card)
				}
			}
		}
		return output.WriteList(c.Stdout, c.Format, c.Fields, cardRows(visible(hits, t, c.P.Has("all")), t))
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
	t := newDeckTree(decks)
	var ids []string
	if ref := c.P.Get("deck"); ref != "" {
		d, err := t.resolve(ref)
		if err != nil {
			return err
		}
		ids = t.subtree(d.ID)
	}
	hits, err := db.Search(query, ids)
	if err != nil {
		return err
	}
	if at, err := db.SyncedAt(); err == nil {
		fmt.Fprintf(c.Stderr, "Searched the local cache, synced %s.\n", at.Format(time.RFC3339))
	}
	return output.WriteList(c.Stdout, c.Format, c.Fields, cardRows(visible(hits, t, c.P.Has("all")), t))
}

// liveMatch is the --live fallback: every word must appear, ignoring case.
func liveMatch(card mochi.Card, query string) bool {
	hay := strings.ToLower(card.Content + "\n" + strings.Join(card.Tags, " "))
	for _, f := range card.Fields {
		hay += "\n" + strings.ToLower(f.Value)
	}
	for _, w := range strings.Fields(strings.ToLower(query)) {
		if !strings.Contains(hay, w) {
			return false
		}
	}
	return true
}

var statsTable = &output.Table{
	Fields:  []string{"deck_id", "deck", "cards", "new", "due", "reviews", "remembered", "retention", "avg_duration"},
	Default: []string{"deck", "cards", "new", "due", "reviews", "retention"},
}

func statsRun(c *Ctx) error {
	db, err := c.cache()
	if err != nil {
		return err
	}
	defer db.Close()
	decks, err := db.Decks()
	if err != nil {
		return err
	}
	t := newDeckTree(decks)
	var scope []string
	if ref := c.P.Get("deck"); ref != "" {
		d, err := t.resolve(ref)
		if err != nil {
			return err
		}
		scope = t.subtree(d.ID)
	}
	cards, err := db.Cards(scope)
	if err != nil {
		return err
	}
	cards = visible(cards, t, false)
	type agg struct {
		cards, newCards, due, reviews, remembered, timed int
		duration                                         float64
	}
	byDeck := map[string]*agg{}
	now := c.Now()
	for _, card := range cards {
		a := byDeck[card.DeckID]
		if a == nil {
			a = &agg{}
			byDeck[card.DeckID] = a
		}
		a.cards++
		if card.New || len(card.Reviews) == 0 {
			a.newCards++
		}
		if n := len(card.Reviews); n > 0 && !card.Archived {
			if due := card.Reviews[n-1].Due; due != nil && !due.Date.After(now) {
				a.due++
			}
		}
		for _, r := range card.Reviews {
			a.reviews++
			if r.Remembered {
				a.remembered++
			}
			if r.Duration != nil {
				a.timed++
				a.duration += *r.Duration
			}
		}
	}
	var rows []output.Row
	for _, id := range t.order {
		a := byDeck[id]
		if a == nil {
			continue
		}
		r := output.Row{
			"deck_id": id, "deck": t.path(id), "cards": a.cards, "new": a.newCards, "due": a.due,
			"reviews": a.reviews, "remembered": a.remembered, "retention": nil, "avg_duration": nil,
		}
		if a.reviews > 0 {
			r["retention"] = math.Round(float64(a.remembered)/float64(a.reviews)*1000) / 1000
		}
		if a.timed > 0 {
			r["avg_duration"] = math.Round(a.duration/float64(a.timed)*10) / 10
		}
		rows = append(rows, r)
	}
	return output.WriteList(c.Stdout, c.Format, c.Fields, rows)
}
