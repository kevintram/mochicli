package app

import (
	"fmt"
	"strings"

	"github.com/kevintram/mochicli/internal/mochi"
	"github.com/kevintram/mochicli/internal/output"
)

// confirmThreshold is how many items a deck trash or batch create may
// affect before it needs --force or --yes.
const confirmThreshold = 25

var deckTable = &output.Table{
	Fields:  []string{"id", "name", "path", "depth", "parent_id", "archived", "trashed", "card_count"},
	Default: []string{"id", "path", "archived"},
}

func deckRow(d mochi.Deck, t *deckTree) output.Row {
	r := output.Row{
		"id": d.ID, "name": d.Name, "path": t.path(d.ID), "depth": t.depth(d.ID),
		"parent_id": nil, "archived": d.Archived, "trashed": t.trashed(d.ID), "card_count": nil,
	}
	if d.ParentID != "" {
		r["parent_id"] = d.ParentID
	}
	if d.CardCount != nil {
		r["card_count"] = *d.CardCount
	}
	return r
}

func decksList(c *Ctx) error {
	t, err := c.liveTree()
	if err != nil {
		return err
	}
	all := c.P.Has("all")
	if c.P.Has("tree") {
		if c.Format != output.TSV {
			return usageErr("--tree prints text only; drop --format")
		}
		for _, id := range t.order {
			if !all && t.trashed(id) {
				continue
			}
			d := t.byID[id]
			mark := ""
			if d.Archived {
				mark = " (archived)"
			}
			if t.trashed(id) {
				mark += " (trashed)"
			}
			fmt.Fprintf(c.Stdout, "%s%s%s\t%s\n", strings.Repeat("  ", t.depth(id)), d.Name, mark, id)
		}
		return nil
	}
	var rows []output.Row
	for _, id := range t.order {
		if all || !t.trashed(id) {
			rows = append(rows, deckRow(t.byID[id], t))
		}
	}
	return output.WriteList(c.Stdout, c.Format, c.Fields, rows)
}

func decksShow(c *Ctx) error {
	t, err := c.liveTree()
	if err != nil {
		return err
	}
	d, err := t.resolve(c.P.Args[0])
	if err != nil {
		return err
	}
	cl, _ := c.Client()
	full, err := cl.GetDeck(c.Context, d.ID)
	if err != nil {
		return err
	}
	return output.WriteOne(c.Stdout, c.Format, c.Fields, deckRow(*full, t))
}

func decksCreate(c *Ctx) error {
	name := strings.TrimSpace(c.P.Args[0])
	if name == "" {
		return usageErr("deck name is empty")
	}
	parentID := ""
	if ref := c.P.Get("parent"); ref != "" {
		t, err := c.liveTree()
		if err != nil {
			return err
		}
		p, err := t.resolve(ref)
		if err != nil {
			return err
		}
		parentID = p.ID
	}
	cl, err := c.Client()
	if err != nil {
		return err
	}
	req := map[string]any{"name": name}
	if parentID != "" {
		req["parent-id"] = parentID
	}
	var created *mochi.Deck
	err = c.write(plan{Op: "decks create", Method: "POST", Path: "decks/", Request: req}, nil, func() (any, error) {
		d, err := cl.CreateDeck(c.Context, name, parentID)
		created = d
		return d, err
	})
	if err != nil || created == nil || c.MCP {
		return err
	}
	fmt.Fprintln(c.Stdout, created.ID)
	return nil
}

// deckUpdate applies attrs to a resolved deck.
func deckUpdate(c *Ctx, op string, d mochi.Deck, attrs map[string]any) error {
	cl, err := c.Client()
	if err != nil {
		return err
	}
	return c.write(plan{Op: op, ID: d.ID, Method: "POST", Path: "decks/" + d.ID, Request: attrs}, d, func() (any, error) {
		return cl.UpdateDeck(c.Context, d.ID, attrs)
	})
}

func resolveArg(c *Ctx) (*deckTree, mochi.Deck, error) {
	t, err := c.liveTree()
	if err != nil {
		return nil, mochi.Deck{}, err
	}
	d, err := t.resolve(c.P.Args[0])
	return t, d, err
}

func decksRename(c *Ctx) error {
	_, d, err := resolveArg(c)
	if err != nil {
		return err
	}
	name := strings.TrimSpace(c.P.Args[1])
	if name == "" {
		return usageErr("new name is empty")
	}
	return deckUpdate(c, "decks rename", d, map[string]any{"name": name})
}

func decksMove(c *Ctx) error {
	t, err := c.liveTree()
	if err != nil {
		return err
	}
	d, err := t.resolveExact(c.P.Args[0])
	if err != nil {
		return err
	}
	switch {
	case c.P.Has("root") && c.P.Has("parent"):
		return usageErr("pass --parent or --root, not both")
	case c.P.Has("root"):
		return deckUpdate(c, "decks move", d, map[string]any{"parent-id": nil})
	case c.P.Has("parent"):
		p, err := t.resolve(c.P.Get("parent"))
		if err != nil {
			return err
		}
		if t.isAncestor(d.ID, p.ID) {
			return bizErr("validation", "cannot move %q under itself or one of its subdecks", t.path(d.ID))
		}
		return deckUpdate(c, "decks move", d, map[string]any{"parent-id": p.ID})
	}
	return usageErr("pass --parent <deck> or --root")
}

func decksArchive(archived bool) func(*Ctx) error {
	return func(c *Ctx) error {
		_, d, err := resolveArg(c)
		if err != nil {
			return err
		}
		op := "decks archive"
		if !archived {
			op = "decks unarchive"
		}
		return deckUpdate(c, op, d, map[string]any{"archived?": archived})
	}
}

func decksTrash(c *Ctx) error {
	t, err := c.liveTree()
	if err != nil {
		return err
	}
	d, err := t.resolveExact(c.P.Args[0])
	if err != nil {
		return err
	}
	cl, err := c.Client()
	if err != nil {
		return err
	}
	sub := t.subtree(d.ID)
	cards := 0
	for _, id := range sub {
		cs, err := cl.ListCards(c.Context, id)
		if err != nil {
			return err
		}
		cards += len(cs)
	}
	affected := cards + len(sub) - 1
	fmt.Fprintf(c.Stderr, "Trashing %q affects %d cards and %d subdecks.\n", t.path(d.ID), cards, len(sub)-1)
	if affected > confirmThreshold && !c.P.Has("force") && !c.P.Has("dry-run") {
		return bizErr("validation", "that is more than %d items; pass --force to trash it. Trashed decks can only be restored in the Mochi app.", confirmThreshold)
	}
	at := c.Now().UTC()
	req := map[string]any{"trashed?": at.Format("2006-01-02T15:04:05.000Z")}
	return c.write(plan{Op: "decks trash", ID: d.ID, Method: "POST", Path: "decks/" + d.ID, Request: req}, d, func() (any, error) {
		return cl.TrashDeck(c.Context, d.ID, at)
	})
}
