package app

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kevintram/mochicli/internal/mochi"
	"github.com/kevintram/mochicli/internal/mochi/mochitest"
)

var update = flag.Bool("update", false, "rewrite golden files")

// harness runs commands against a fake server with an isolated home.
type harness struct {
	t   *testing.T
	srv *mochitest.Server
	app *App
	now time.Time
}

func newHarness(t *testing.T) *harness {
	srv := mochitest.New()
	t.Cleanup(srv.Close)
	h := &harness{t: t, srv: srv, now: time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)}
	home := t.TempDir()
	h.app = &App{
		Getenv:    func(string) string { return "" },
		Home:      home,
		Now:       func() time.Time { return h.now },
		LoadKey:   func() (string, error) { return "test-key", nil },
		NewClient: func(string) *mochi.Client { return srv.Client() },
	}
	return h
}

// run runs argv with stdin and returns stdout, stderr and the exit code.
func (h *harness) run(stdin string, argv ...string) (string, string, int) {
	var out, errb bytes.Buffer
	h.app.Stdin, h.app.Stdout, h.app.Stderr = strings.NewReader(stdin), &out, &errb
	code := h.app.Run(context.Background(), argv)
	return out.String(), errb.String(), code
}

// ok runs argv and fails the test unless it exits 0.
func (h *harness) ok(argv ...string) string {
	h.t.Helper()
	out, errs, code := h.run("", argv...)
	if code != 0 {
		h.t.Fatalf("%v exited %d: %s%s", argv, code, errs, out)
	}
	return out
}

func (h *harness) content(id string) string {
	card, err := h.srv.Client().GetCard(context.Background(), id)
	if err != nil {
		h.t.Fatal(err)
	}
	return card.Content
}

func TestHelpAllGolden(t *testing.T) {
	h := newHarness(t)
	got := h.ok("help", "all")
	path := filepath.Join("testdata", "help-all.golden")
	if *update {
		os.MkdirAll("testdata", 0o755)
		os.WriteFile(path, []byte(got), 0o644)
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%v (run with -update)", err)
	}
	if got != string(want) {
		t.Errorf("help all changed; review it and run go test ./internal/app -update")
	}
}

func TestExitCodes(t *testing.T) {
	h := newHarness(t)
	if _, _, code := h.run("", "nope"); code != ExitUsage {
		t.Errorf("unknown command: exit %d, want %d", code, ExitUsage)
	}
	if _, _, code := h.run("", "cards", "edit"); code != ExitUsage {
		t.Errorf("missing argument: exit %d, want %d", code, ExitUsage)
	}
	if _, _, code := h.run("", "cards", "cat", "missing"); code != ExitBusiness {
		t.Errorf("unknown card: exit %d, want %d", code, ExitBusiness)
	}
	out, _, _ := h.run("", "cards", "show", "missing", "--format", "json")
	var e struct {
		Error struct{ Code string } `json:"error"`
	}
	if err := json.Unmarshal([]byte(out), &e); err != nil || e.Error.Code != "not_found" {
		t.Errorf("JSON error = %q, want code not_found on stdout", out)
	}
}

func TestDeckPathsAndAmbiguity(t *testing.T) {
	h := newHarness(t)
	swe := h.srv.AddDeck("SWE", "")
	ops := h.srv.AddDeck("Ops", swe)
	net1 := h.srv.AddDeck("Networking", ops)
	h.srv.AddDeck("Networking", swe)
	slash := h.srv.AddDeck("a/b", "")

	if got := h.ok("decks", "show", "Ops/Networking", "--fields", "id"); strings.TrimSpace(got) != net1 {
		t.Errorf("suffix path resolved to %q, want %s", got, net1)
	}
	_, errs, code := h.run("", "decks", "show", "networking")
	if code != ExitBusiness || !strings.Contains(errs, "matches 2 decks") || !strings.Contains(errs, "SWE/Ops/Networking") {
		t.Errorf("ambiguous name: exit %d, %q", code, errs)
	}
	if got := h.ok("decks", "show", `a\/b`, "--fields", "id"); strings.TrimSpace(got) != slash {
		t.Errorf("escaped slash path resolved to %q, want %s", got, slash)
	}
}

func TestEditIsAtomicAndChecksHash(t *testing.T) {
	h := newHarness(t)
	d := h.srv.AddDeck("D", "")
	id := h.srv.AddCard(d, "What is {{2+2}}?\n---\nfour")

	// The second edit fails, so the first must not be written either.
	if _, _, code := h.run("", "cards", "edit", id, "--find", "four", "--replace", "4", "--find", "nope", "--delete"); code != ExitBusiness {
		t.Fatalf("failing batch exited %d", code)
	}
	if got := h.content(id); !strings.Contains(got, "four") {
		t.Fatalf("partial edit was written: %q", got)
	}

	var cat struct{ Hash string }
	json.Unmarshal([]byte(h.ok("cards", "cat", id, "--format", "json")), &cat)
	h.ok("cards", "edit", id, "--find", "four", "--replace", "4", "--if-hash", cat.Hash)
	_, errs, code := h.run("", "cards", "edit", id, "--find", "4", "--replace", "5", "--if-hash", cat.Hash)
	if code != ExitBusiness || !strings.Contains(errs, "changed since it was read") {
		t.Fatalf("stale hash: exit %d, %q", code, errs)
	}
}

func TestApplyEdits(t *testing.T) {
	cases := []struct {
		name, text, want string
		edits            []editAction
		opts             editOptions
		wantErr          bool
	}{
		{name: "replace", text: "a b c", edits: []editAction{{find: "b", kind: "replace", text: "B"}}, want: "a B c"},
		{name: "insert around", text: "x", edits: []editAction{{find: "x", kind: "insert-before", text: "<"}, {find: "x", kind: "insert-after", text: ">"}}, want: "<x>"},
		{name: "ambiguous without all", text: "aa", edits: []editAction{{find: "a", kind: "delete"}}, wantErr: true},
		{name: "all", text: "aa", edits: []editAction{{find: "a", kind: "delete"}}, opts: editOptions{all: true}, want: ""},
		{name: "ignore case", text: "Go go", edits: []editAction{{find: "GO", kind: "replace", text: "x"}}, opts: editOptions{all: true, ignoreCase: true}, want: "x x"},
		{name: "word", text: "cat category", edits: []editAction{{find: "cat", kind: "replace", text: "dog"}}, opts: editOptions{word: true}, want: "dog category"},
		{name: "unicode word", text: "café cafés", edits: []editAction{{find: "café", kind: "replace", text: "x"}}, opts: editOptions{word: true}, want: "x cafés"},
		{name: "inside cloze", text: "{{Paris}} is", edits: []editAction{{find: "Paris", kind: "replace", text: "Rome"}}, want: "{{Rome}} is"},
		{name: "whole cloze", text: "{{Paris}} is", edits: []editAction{{find: "{{Paris}}", kind: "replace", text: "{{Rome}}"}}, want: "{{Rome}} is"},
		{name: "splits cloze", text: "{{Paris}} is", edits: []editAction{{find: "}} is", kind: "delete"}}, wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := applyEdits(tc.text, tc.edits, tc.opts)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("got %q, want an error", got)
				}
				return
			}
			if err != nil || got != tc.want {
				t.Fatalf("got %q, %v; want %q", got, err, tc.want)
			}
		})
	}
}

func TestWriteSafety(t *testing.T) {
	h := newHarness(t)
	d := h.srv.AddDeck("D", "")
	id := h.srv.AddCard(d, "Q ![](@media/a.png)")

	h.ok("cards", "overwrite", id, "--content", "new ![](@media/a.png)", "--dry-run")
	if got := h.content(id); got != "Q ![](@media/a.png)" {
		t.Fatalf("--dry-run wrote: %q", got)
	}

	if _, errs, code := h.run("", "cards", "overwrite", id, "--content", "Q"); code != ExitBusiness || !strings.Contains(errs, "@media/a.png") {
		t.Fatalf("dropping media: exit %d, %q", code, errs)
	}
	h.ok("cards", "overwrite", id, "--content", "Q", "--force")

	// MCP mode requires --if-hash on content writes.
	h.app.MCP = true
	if _, _, code := h.run("", "cards", "append", id, "--content", "x"); code != ExitUsage {
		t.Fatalf("MCP append without --if-hash exited %d", code)
	}
	h.app.MCP = false

	lines := []string{}
	for range confirmThreshold + 1 {
		lines = append(lines, `{"content":"c"}`)
	}
	if _, errs, code := h.run(strings.Join(lines, "\n"), "cards", "create", "--batch", "--deck", d); code != ExitBusiness || !strings.Contains(errs, "--yes") {
		t.Fatalf("large batch without --yes: exit %d, %q", code, errs)
	}
}

func TestBatchReportsPartialFailure(t *testing.T) {
	h := newHarness(t)
	d := h.srv.AddDeck("D", "")
	h.srv.FailContent = "bad"
	out, errs, code := h.run("{\"content\":\"good\"}\n{\"content\":\"bad\"}\n", "cards", "create", "--batch", "--deck", d)
	if code != ExitBusiness || !strings.Contains(errs, "1 of 2") {
		t.Fatalf("exit %d, %q", code, errs)
	}
	rows := strings.Split(strings.TrimSpace(out), "\n")
	if len(rows) != 2 || !strings.Contains(rows[0], "\tok\t") || !strings.Contains(rows[1], "\terror\t") {
		t.Fatalf("rows = %q", rows)
	}
}

func TestTrashAndRestore(t *testing.T) {
	h := newHarness(t)
	d := h.srv.AddDeck("D", "")
	id := h.srv.AddCard(d, "Q")
	h.ok("cards", "trash", id)
	if got := h.ok("cards", "show", id, "--fields", "trashed"); strings.TrimSpace(got) != "true" {
		t.Fatalf("after trash, trashed = %q", got)
	}
	h.ok("cards", "restore", id)
	if got := h.ok("cards", "show", id, "--fields", "deck_id,trashed"); strings.TrimSpace(got) != d+"\tfalse" {
		t.Fatalf("after restore = %q", got)
	}

	sub := h.srv.AddDeck("Big", d)
	for range confirmThreshold + 1 {
		h.srv.AddCard(sub, "x")
	}
	if _, _, code := h.run("", "decks", "trash", sub); code != ExitBusiness {
		t.Fatalf("trashing a large deck without --force exited %d", code)
	}
	h.ok("decks", "trash", sub, "--force")
}

func TestSyncSearchAndTags(t *testing.T) {
	h := newHarness(t)
	d := h.srv.AddDeck("Lang", "")
	jp := h.srv.AddDeck("Japanese", d)
	a := h.srv.AddCard(jp, "Hiragana basics", "kana")
	h.srv.AddCard(d, "Unrelated")

	if _, _, code := h.run("", "cards", "search", "hiragana"); code != ExitBusiness {
		t.Fatalf("search without a cache exited %d", code)
	}
	h.ok("sync")
	if got := h.ok("cards", "search", "hira", "--fields", "id"); strings.TrimSpace(got) != a {
		t.Fatalf("prefix search = %q", got)
	}
	if got := h.ok("cards", "search", `"quote`, "--fields", "id"); got != "" {
		t.Fatalf("FTS syntax in the query leaked: %q", got)
	}
	if got := h.ok("cards", "list", "--tag", "#kana", "--fields", "id"); strings.TrimSpace(got) != a {
		t.Fatalf("tag filter = %q", got)
	}
	h.ok("cards", "tag", "add", a, "extra")
	if got := h.ok("cards", "show", a, "--fields", "tags"); strings.TrimSpace(got) != "kana,extra" {
		t.Fatalf("tags = %q", got)
	}
	h.ok("cards", "tag", "rm", a, "KANA")
	if got := h.ok("cards", "show", a, "--fields", "tags"); strings.TrimSpace(got) != "extra" {
		t.Fatalf("tags after rm = %q", got)
	}
}

func TestIfHashCoversTagsAndRejectsEmpty(t *testing.T) {
	h := newHarness(t)
	d := h.srv.AddDeck("D", "")
	id := h.srv.AddCard(d, "Q")
	if _, _, code := h.run("", "cards", "append", id, "--content", "x", "--if-hash", ""); code != ExitUsage {
		t.Fatalf("empty --if-hash exited %d", code)
	}
	var cat struct{ Hash string }
	json.Unmarshal([]byte(h.ok("cards", "cat", id, "--format", "json")), &cat)
	h.ok("cards", "tag", "add", id, "t1")
	if _, _, code := h.run("", "cards", "append", id, "--content", "x", "--if-hash", cat.Hash); code != ExitBusiness {
		t.Fatalf("hash taken before a tag change was accepted: exit %d", code)
	}
}

func TestEscapesAreOptIn(t *testing.T) {
	h := newHarness(t)
	d := h.srv.AddDeck("D", "")
	id := strings.TrimSpace(h.ok("cards", "create", "--deck", d, "--content", `$\frac{a}{b}$ \n`))
	if got := h.content(id); got != `$\frac{a}{b}$ \n` {
		t.Fatalf("literal content changed: %q", got)
	}
	h.ok("cards", "overwrite", id, "--content", `a\nb`, "--escapes")
	if got := h.content(id); got != "a\nb" {
		t.Fatalf("--escapes content = %q", got)
	}
}

func TestDestructiveDeckCommandsNeedFullPath(t *testing.T) {
	h := newHarness(t)
	p := h.srv.AddDeck("Parent", "")
	h.srv.AddDeck("Child", p)
	if _, errs, code := h.run("", "decks", "trash", "Child"); code != ExitBusiness || !strings.Contains(errs, "Parent/Child") {
		t.Fatalf("suffix match on trash: exit %d, %q", code, errs)
	}
	h.ok("decks", "trash", "parent/child")
}

func TestJSONErrorsFollowParsedFormat(t *testing.T) {
	h := newHarness(t)
	out, _, code := h.run("", "cards", "show", "missing", "--format=json")
	if code != ExitBusiness || !strings.Contains(out, `"not_found"`) {
		t.Fatalf("exit %d, stdout %q", code, out)
	}
}

func TestGroupHelpFlag(t *testing.T) {
	h := newHarness(t)
	if got := h.ok("cards", "--help"); !strings.Contains(got, "SUBCOMMANDS") {
		t.Fatalf("cards --help = %q", got)
	}
}
