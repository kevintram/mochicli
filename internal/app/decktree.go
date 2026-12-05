package app

import (
	"sort"
	"strings"

	"github.com/kevintram/mochicli/internal/mochi"
)

// deckTree indexes decks by id and path.
type deckTree struct {
	byID     map[string]mochi.Deck
	children map[string][]string
	order    []string // ids in path order
}

func newDeckTree(decks []mochi.Deck) *deckTree {
	t := &deckTree{byID: map[string]mochi.Deck{}, children: map[string][]string{}}
	for _, d := range decks {
		t.byID[d.ID] = d
	}
	for _, d := range decks {
		parent := d.ParentID
		if _, ok := t.byID[parent]; !ok {
			parent = ""
		}
		t.children[parent] = append(t.children[parent], d.ID)
	}
	for _, ids := range t.children {
		sort.Slice(ids, func(i, j int) bool {
			a, b := t.byID[ids[i]], t.byID[ids[j]]
			if a.Sort != b.Sort {
				return a.Sort < b.Sort
			}
			return strings.ToLower(a.Name) < strings.ToLower(b.Name)
		})
	}
	var walk func(string)
	walk = func(id string) {
		for _, c := range t.children[id] {
			t.order = append(t.order, c)
			walk(c)
		}
	}
	walk("")
	return t
}

// segments returns the names from the root down to id.
func (t *deckTree) segments(id string) []string {
	var segs []string
	seen := map[string]bool{}
	for cur := id; cur != "" && !seen[cur]; {
		seen[cur] = true
		d, ok := t.byID[cur]
		if !ok {
			break
		}
		segs = append([]string{d.Name}, segs...)
		cur = d.ParentID
	}
	return segs
}

// path returns the escaped path of a deck, such as "SWE/Frontend/Web".
func (t *deckTree) path(id string) string {
	segs := t.segments(id)
	for i, s := range segs {
		segs[i] = escapeSegment(s)
	}
	return strings.Join(segs, "/")
}

func (t *deckTree) depth(id string) int { return len(t.segments(id)) - 1 }

// trashed reports whether a deck or any ancestor is trashed.
func (t *deckTree) trashed(id string) bool {
	seen := map[string]bool{}
	for cur := id; cur != "" && !seen[cur]; {
		seen[cur] = true
		d, ok := t.byID[cur]
		if !ok {
			return false
		}
		if d.Trashed != nil {
			return true
		}
		cur = d.ParentID
	}
	return false
}

// subtree returns id and every descendant.
func (t *deckTree) subtree(id string) []string {
	out := []string{id}
	for _, c := range t.children[id] {
		out = append(out, t.subtree(c)...)
	}
	return out
}

// isAncestor reports whether a is id or an ancestor of id.
func (t *deckTree) isAncestor(a, id string) bool {
	seen := map[string]bool{}
	for cur := id; cur != "" && !seen[cur]; {
		if cur == a {
			return true
		}
		seen[cur] = true
		cur = t.byID[cur].ParentID
	}
	return false
}

// resolveExact finds a deck by id or full path only. Destructive commands
// use it so a short name cannot hit the wrong deck.
func (t *deckTree) resolveExact(ref string) (mochi.Deck, error) {
	d, err := t.resolve(ref)
	if err != nil {
		return d, err
	}
	if d.ID != ref && !equalFold(t.segments(d.ID), splitPath(ref)) {
		return mochi.Deck{}, bizErr("validation", "give the full path %q or the id %s", t.path(d.ID), d.ID)
	}
	return d, nil
}

// resolve finds one deck by id or path. A path matches from the root, or
// failing that as a suffix ("Web" or "Frontend/Web"), case-insensitively.
// Trashed decks are only found by id. More than one match is an error.
func (t *deckTree) resolve(ref string) (mochi.Deck, error) {
	if d, ok := t.byID[ref]; ok {
		return d, nil
	}
	want := splitPath(ref)
	if len(want) == 0 {
		return mochi.Deck{}, usageErr("empty deck reference")
	}
	var exact, suffix []string
	for _, id := range t.order {
		if t.trashed(id) {
			continue
		}
		segs := t.segments(id)
		if len(segs) < len(want) || !equalFold(segs[len(segs)-len(want):], want) {
			continue
		}
		if len(segs) == len(want) {
			exact = append(exact, id)
		} else {
			suffix = append(suffix, id)
		}
	}
	matches := exact
	if len(matches) == 0 {
		matches = suffix
	}
	switch len(matches) {
	case 0:
		return mochi.Deck{}, bizErr("not_found", "no deck matches %q", ref)
	case 1:
		return t.byID[matches[0]], nil
	}
	var lines []string
	var detail []map[string]string
	for _, id := range matches {
		lines = append(lines, "  "+id+"\t"+t.path(id))
		detail = append(detail, map[string]string{"id": id, "path": t.path(id)})
	}
	return mochi.Deck{}, &Error{
		Code:   "ambiguous",
		Msg:    "deck " + quote(ref) + " matches " + itoa(len(matches)) + " decks; use an id or a longer path:\n" + strings.Join(lines, "\n"),
		Exit:   ExitBusiness,
		Detail: map[string]any{"candidates": detail},
	}
}

func equalFold(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if !strings.EqualFold(a[i], b[i]) {
			return false
		}
	}
	return true
}

func escapeSegment(s string) string {
	return strings.NewReplacer(`\`, `\\`, `/`, `\/`).Replace(s)
}

// splitPath splits on unescaped "/" and unescapes each segment.
func splitPath(p string) []string {
	var segs []string
	var cur strings.Builder
	for i := 0; i < len(p); i++ {
		switch {
		case p[i] == '\\' && i+1 < len(p):
			cur.WriteByte(p[i+1])
			i++
		case p[i] == '/':
			segs = append(segs, cur.String())
			cur.Reset()
		default:
			cur.WriteByte(p[i])
		}
	}
	segs = append(segs, cur.String())
	out := segs[:0]
	for _, s := range segs {
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, s)
		}
	}
	return out
}
