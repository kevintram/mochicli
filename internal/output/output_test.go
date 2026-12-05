package output

import (
	"bytes"
	"flag"
	"os"
	"path/filepath"
	"testing"
)

var update = flag.Bool("update", false, "rewrite golden files")

func TestFormatsGolden(t *testing.T) {
	rows := []Row{
		{"id": "a1", "name": "Tab\there", "tags": []string{"x", "y"}, "n": 3, "body": "line one\nline \\two"},
		{"id": "b2", "name": `Comma, "quoted"`, "tags": []string{}, "n": 0, "body": nil},
	}
	fields := []string{"id", "name", "tags", "n", "body"}
	for _, f := range []Format{TSV, CSV, JSON} {
		var buf bytes.Buffer
		if err := WriteList(&buf, f, fields, rows); err != nil {
			t.Fatal(err)
		}
		golden(t, "list."+string(f), buf.Bytes())
	}
	var one bytes.Buffer
	if err := WriteOne(&one, JSON, []string{"id", "n"}, rows[0]); err != nil {
		t.Fatal(err)
	}
	golden(t, "one.json", one.Bytes())
}

func TestUnescapeRoundTrip(t *testing.T) {
	for _, s := range []string{"plain", "a\tb\nc\\d\re", `trailing\`, `\q stays`} {
		if got := Unescape(EscapeTSV(s)); got != s {
			t.Errorf("Unescape(EscapeTSV(%q)) = %q", s, got)
		}
	}
	if got := Unescape(`\q`); got != `\q` {
		t.Errorf("unknown escape changed: %q", got)
	}
}

func TestSelectRejectsUnknownFields(t *testing.T) {
	tb := Table{Fields: []string{"id", "name"}, Default: []string{"id"}}
	if _, err := tb.Select("id,nope"); err == nil {
		t.Fatal("want an error for an unknown field")
	}
	if got, _ := tb.Select("all"); len(got) != 2 {
		t.Fatalf("all = %v", got)
	}
}

func golden(t *testing.T, name string, got []byte) {
	t.Helper()
	path := filepath.Join("testdata", name+".golden")
	if *update {
		os.MkdirAll("testdata", 0o755)
		if err := os.WriteFile(path, got, 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%v (run with -update)", err)
	}
	if !bytes.Equal(got, want) {
		t.Errorf("%s mismatch:\n--- got\n%s\n--- want\n%s", name, got, want)
	}
}
