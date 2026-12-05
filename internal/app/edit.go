package app

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// editAction is one --find paired with the action that follows it in argv.
type editAction struct {
	find   string
	kind   string // replace, insert-after, insert-before, delete
	text   string
	parsed bool
}

// editOptions are the matching flags shared by every action.
type editOptions struct {
	all, ignoreCase, word bool
}

// pairEdits pairs each --find with the action flag that follows it.
func pairEdits(opts []Opt, text func(string) string) ([]editAction, error) {
	var edits []editAction
	for _, o := range opts {
		switch o.Name {
		case "find":
			if n := len(edits); n > 0 && !edits[n-1].parsed {
				return nil, usageErr("--find %q has no action; follow it with --replace, --insert-after, --insert-before or --delete", edits[n-1].find)
			}
			f := text(o.Value)
			if f == "" {
				return nil, usageErr("--find is empty")
			}
			edits = append(edits, editAction{find: f})
		case "replace", "insert-after", "insert-before", "delete":
			n := len(edits)
			if n == 0 || edits[n-1].parsed {
				return nil, usageErr("--%s must follow a --find", o.Name)
			}
			edits[n-1].kind, edits[n-1].text, edits[n-1].parsed = o.Name, text(o.Value), true
		}
	}
	if len(edits) == 0 {
		return nil, usageErr("pass at least one --find with an action")
	}
	if !edits[len(edits)-1].parsed {
		return nil, usageErr("--find %q has no action", edits[len(edits)-1].find)
	}
	return edits, nil
}

// applyEdits applies every edit in order to text. If any edit fails, the
// error is returned and text is unchanged: the caller writes nothing.
func applyEdits(text string, edits []editAction, o editOptions) (string, error) {
	for _, e := range edits {
		spans := findSpans(text, e.find, o)
		if len(spans) == 0 {
			return "", bizErr("not_found", "--find %q matches nothing", e.find)
		}
		if len(spans) > 1 && !o.all {
			return "", bizErr("ambiguous", "--find %q matches %d times; make it longer or pass --all", e.find, len(spans))
		}
		cloze := clozeSpans(text)
		for _, s := range spans {
			if splitsCloze(s, cloze) {
				return "", bizErr("validation", "--find %q would split a {{cloze}} marker; include the whole marker", e.find)
			}
		}
		var b strings.Builder
		prev := 0
		for _, s := range spans {
			b.WriteString(text[prev:s[0]])
			match := text[s[0]:s[1]]
			switch e.kind {
			case "replace":
				b.WriteString(e.text)
			case "insert-after":
				b.WriteString(match + e.text)
			case "insert-before":
				b.WriteString(e.text + match)
			case "delete":
			}
			prev = s[1]
		}
		b.WriteString(text[prev:])
		text = b.String()
	}
	return text, nil
}

// findSpans returns the byte ranges of non-overlapping matches.
func findSpans(text, find string, o editOptions) [][2]int {
	pat := regexp.QuoteMeta(find)
	if o.ignoreCase {
		pat = "(?i)" + pat
	}
	var out [][2]int
	for _, m := range regexp.MustCompile(pat).FindAllStringIndex(text, -1) {
		if o.word && !wordBounded(text, m[0], m[1]) {
			continue
		}
		out = append(out, [2]int{m[0], m[1]})
	}
	return out
}

func isWordRune(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' }

func wordBounded(text string, start, end int) bool {
	if start > 0 {
		r, _ := utf8.DecodeLastRuneInString(text[:start])
		first, _ := utf8.DecodeRuneInString(text[start:])
		if isWordRune(r) && isWordRune(first) {
			return false
		}
	}
	if end < len(text) {
		r, _ := utf8.DecodeRuneInString(text[end:])
		last, _ := utf8.DecodeLastRuneInString(text[:end])
		if isWordRune(r) && isWordRune(last) {
			return false
		}
	}
	return true
}

var clozeRe = regexp.MustCompile(`(?s)\{\{.*?\}\}`)

func clozeSpans(text string) [][2]int {
	var out [][2]int
	for _, m := range clozeRe.FindAllStringIndex(text, -1) {
		out = append(out, [2]int{m[0], m[1]})
	}
	return out
}

// splitsCloze reports whether span cuts through a cloze marker: it starts
// or ends strictly inside the marker's braces without covering all of it.
// A span entirely inside the answer (between the braces) is allowed.
func splitsCloze(span [2]int, cloze [][2]int) bool {
	for _, c := range cloze {
		innerStart, innerEnd := c[0]+2, c[1]-2
		inside := span[0] >= innerStart && span[1] <= innerEnd
		covers := span[0] <= c[0] && span[1] >= c[1]
		overlaps := span[0] < c[1] && span[1] > c[0]
		if overlaps && !inside && !covers {
			return true
		}
	}
	return false
}

func cardsEdit(c *Ctx) error {
	edits, err := pairEdits(c.P.Opts, c.text)
	if err != nil {
		return err
	}
	card, err := c.fetchCard(c.P.Args[0])
	if err != nil {
		return err
	}
	o := editOptions{all: c.P.Has("all"), ignoreCase: c.P.Has("ignore-case"), word: c.P.Has("word")}
	if id := c.P.Get("field"); id != "" {
		f, ok := card.Fields[id]
		if !ok {
			return bizErr("not_found", "card %s has no field %q", card.ID, id)
		}
		next, err := applyEdits(f.Value, edits, o)
		if err != nil {
			return err
		}
		if err := c.checkMedia(f.Value, next); err != nil {
			return err
		}
		return c.updateCard("cards edit", card, map[string]any{"fields": withField(card.Fields, id, next)})
	}
	next, err := applyEdits(card.Content, edits, o)
	if err != nil {
		return err
	}
	if err := c.checkMedia(card.Content, next); err != nil {
		return err
	}
	return c.updateCard("cards edit", card, map[string]any{"content": next})
}
