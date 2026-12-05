// Package output renders records as TSV, CSV or JSON, following bearcli's
// conventions.
package output

import (
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"strings"
)

// Format is an output format.
type Format string

const (
	TSV  Format = "tsv"
	CSV  Format = "csv"
	JSON Format = "json"
)

// ParseFormat validates a --format value.
func ParseFormat(s string) (Format, error) {
	switch Format(s) {
	case TSV, CSV, JSON:
		return Format(s), nil
	}
	return "", fmt.Errorf("invalid --format %q: want tsv, csv or json", s)
}

// Row is one record. Values are strings, numbers, booleans, string slices or
// nested JSON-encodable values.
type Row map[string]any

// Table describes the fields a command can print.
type Table struct {
	// Fields lists every field name, in display order.
	Fields []string
	// Default is the subset printed without --fields.
	Default []string
}

// Select resolves a --fields value against the table. An empty value means
// the default set; "all" means every field.
func (t Table) Select(spec string) ([]string, error) {
	switch spec {
	case "":
		return t.Default, nil
	case "all":
		return t.Fields, nil
	}
	known := map[string]bool{}
	for _, f := range t.Fields {
		known[f] = true
	}
	var out []string
	for _, f := range strings.Split(spec, ",") {
		f = strings.TrimSpace(f)
		if f == "" {
			continue
		}
		if !known[f] {
			return nil, fmt.Errorf("unknown field %q; valid fields: %s", f, strings.Join(t.Fields, ", "))
		}
		out = append(out, f)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("--fields is empty")
	}
	return out, nil
}

// WriteList writes many rows. JSON output is always an array.
func WriteList(w io.Writer, f Format, fields []string, rows []Row) error {
	switch f {
	case JSON:
		out := make([]map[string]any, 0, len(rows))
		for _, r := range rows {
			out = append(out, pick(r, fields))
		}
		return writeJSON(w, out)
	case CSV:
		cw := csv.NewWriter(w)
		if err := cw.Write(fields); err != nil {
			return err
		}
		for _, r := range rows {
			if err := cw.Write(cells(r, fields)); err != nil {
				return err
			}
		}
		cw.Flush()
		return cw.Error()
	default:
		for _, r := range rows {
			vals := cells(r, fields)
			for i, v := range vals {
				vals[i] = EscapeTSV(v)
			}
			if _, err := fmt.Fprintln(w, strings.Join(vals, "\t")); err != nil {
				return err
			}
		}
		return nil
	}
}

// WriteOne writes a single row. JSON output is an object.
func WriteOne(w io.Writer, f Format, fields []string, r Row) error {
	if f == JSON {
		return writeJSON(w, pick(r, fields))
	}
	return WriteList(w, f, fields, []Row{r})
}

// WriteJSON writes any value as indented JSON.
func WriteJSON(w io.Writer, v any) error { return writeJSON(w, v) }

func writeJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

func pick(r Row, fields []string) map[string]any {
	out := make(map[string]any, len(fields))
	for _, f := range fields {
		v, ok := r[f]
		if !ok {
			v = nil
		}
		out[f] = v
	}
	return out
}

func cells(r Row, fields []string) []string {
	out := make([]string, len(fields))
	for i, f := range fields {
		out[i] = Cell(r[f])
	}
	return out
}

// Cell renders one value for TSV or CSV. Lists are comma-joined; nested
// values are compact JSON.
func Cell(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return x
	case []string:
		return strings.Join(x, ",")
	case bool, int, int64, float64:
		return fmt.Sprint(x)
	default:
		b, err := json.Marshal(x)
		if err != nil {
			return fmt.Sprint(x)
		}
		return string(b)
	}
}

// EscapeTSV escapes backslash, tab, newline and carriage return.
func EscapeTSV(s string) string {
	return strings.NewReplacer(`\`, `\\`, "\t", `\t`, "\n", `\n`, "\r", `\r`).Replace(s)
}

// Unescape interprets \n, \t, \r and \\ in a text flag. Other backslash
// sequences are kept as written.
func Unescape(s string) string {
	if !strings.Contains(s, `\`) {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] != '\\' || i == len(s)-1 {
			b.WriteByte(s[i])
			continue
		}
		switch s[i+1] {
		case 'n':
			b.WriteByte('\n')
		case 't':
			b.WriteByte('\t')
		case 'r':
			b.WriteByte('\r')
		case '\\':
			b.WriteByte('\\')
		default:
			b.WriteByte('\\')
			b.WriteByte(s[i+1])
		}
		i++
	}
	return b.String()
}
