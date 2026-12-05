package app

import (
	"fmt"
	"strings"

	"github.com/kevintram/mochicli/internal/output"
)

// Flag is one option a command accepts. A flag with an empty Value takes no
// argument.
type Flag struct {
	Name   string
	Short  string
	Value  string
	Help   string
	Repeat bool
}

// Arg is one positional argument.
type Arg struct {
	Name     string
	Help     string
	Optional bool
	Variadic bool
}

// Command is a leaf command such as `cards edit`.
type Command struct {
	Path     string
	Abstract string
	// Discussion is printed after OPTIONS in detailed help.
	Discussion string
	Args       []Arg
	Flags      []Flag
	// Table, when set, makes the command accept --format and --fields.
	Table *output.Table
	// Write marks a command that changes the account. It gets --dry-run,
	// and in MCP mode prints the record it wrote.
	Write bool
	// NeedsHash marks a write that changes card content or tags. In MCP
	// mode it must carry --if-hash.
	NeedsHash bool
	Run       func(*Ctx) error
}

// Group is a non-leaf command such as `cards`.
type Group struct {
	Path     string
	Abstract string
}

func (c *Command) allFlags() []Flag {
	fs := append([]Flag(nil), c.Flags...)
	if c.Table != nil {
		fs = append(fs,
			Flag{Name: "format", Value: "format", Help: "Output format: tsv, csv, json. (default: tsv)"},
			Flag{Name: "fields", Value: "fields", Help: "Fields to print, comma-separated, or \"all\". Default: " + strings.Join(c.Table.Default, ",") + "."},
		)
	}
	if c.Write {
		fs = append(fs, Flag{Name: "dry-run", Help: "Print the resolved ids and requests instead of sending them."})
	}
	return append(fs, Flag{Name: "help", Short: "h", Help: "Show help information."})
}

// Opt is one parsed option, in argv order.
type Opt struct {
	Name  string
	Value string
}

// Parsed is a command's arguments after flag parsing.
type Parsed struct {
	Args []string
	Opts []Opt
}

// Has reports whether a flag was given.
func (p Parsed) Has(name string) bool {
	for _, o := range p.Opts {
		if o.Name == name {
			return true
		}
	}
	return false
}

// Get returns the last value of a flag.
func (p Parsed) Get(name string) string {
	v := ""
	for _, o := range p.Opts {
		if o.Name == name {
			v = o.Value
		}
	}
	return v
}

// All returns every value of a repeatable flag, in order.
func (p Parsed) All(name string) []string {
	var vs []string
	for _, o := range p.Opts {
		if o.Name == name {
			vs = append(vs, o.Value)
		}
	}
	return vs
}

// parse parses argv for one command. It keeps options in argv order, which
// `cards edit` relies on to pair each --find with its action.
func (c *Command) parse(argv []string) (Parsed, error) {
	flags := c.allFlags()
	byName := map[string]Flag{}
	for _, f := range flags {
		byName["--"+f.Name] = f
		if f.Short != "" {
			byName["-"+f.Short] = f
		}
	}
	var p Parsed
	seen := map[string]bool{}
	for i := 0; i < len(argv); i++ {
		a := argv[i]
		if a == "--" {
			p.Args = append(p.Args, argv[i+1:]...)
			break
		}
		if !strings.HasPrefix(a, "-") || a == "-" {
			p.Args = append(p.Args, a)
			continue
		}
		name, val, hasVal := strings.Cut(a, "=")
		f, ok := byName[name]
		if !ok {
			return p, usageErr("unknown option %s for `%s`", name, c.Path)
		}
		if f.Value == "" {
			if hasVal {
				return p, usageErr("option --%s takes no value", f.Name)
			}
		} else if !hasVal {
			if i+1 >= len(argv) {
				return p, usageErr("option --%s needs a value", f.Name)
			}
			i++
			val = argv[i]
		}
		if seen[f.Name] && !f.Repeat {
			return p, usageErr("option --%s given more than once", f.Name)
		}
		seen[f.Name] = true
		p.Opts = append(p.Opts, Opt{Name: f.Name, Value: val})
	}
	if p.Has("help") {
		return p, nil
	}
	return p, c.checkArgs(p.Args)
}

func (c *Command) checkArgs(args []string) error {
	min, max := 0, 0
	for _, a := range c.Args {
		if !a.Optional {
			min++
		}
		if a.Variadic {
			max = -1
		} else if max >= 0 {
			max++
		}
	}
	if len(args) < min {
		return usageErr("missing argument <%s>; see `mochicli help %s`", c.Args[len(args)].Name, c.Path)
	}
	if max >= 0 && len(args) > max {
		return usageErr("unexpected argument %q; see `mochicli help %s`", args[max], c.Path)
	}
	return nil
}

// usageLine is the USAGE line for a command.
func (c *Command) usageLine() string {
	parts := []string{"mochicli", c.Path, "[<options>]"}
	for _, a := range c.Args {
		s := "<" + a.Name + ">"
		if a.Variadic {
			s += " ..."
		}
		if a.Optional {
			s = "[" + s + "]"
		}
		parts = append(parts, s)
	}
	return strings.Join(parts, " ")
}

// help renders detailed help in bearcli's layout.
func (c *Command) help() string {
	var b strings.Builder
	fmt.Fprintf(&b, "OVERVIEW: %s\n\nUSAGE: %s\n", c.Abstract, c.usageLine())
	if len(c.Args) > 0 {
		b.WriteString("\nARGUMENTS:\n")
		for _, a := range c.Args {
			writeItem(&b, "<"+a.Name+">", a.Help)
		}
	}
	b.WriteString("\nOPTIONS:\n")
	for _, f := range c.allFlags() {
		label := "--" + f.Name
		if f.Short != "" {
			label = "-" + f.Short + ", " + label
		}
		if f.Value != "" {
			label += " <" + f.Value + ">"
		}
		h := f.Help
		if f.Repeat {
			h += " Repeatable."
		}
		writeItem(&b, label, h)
	}
	if c.Discussion != "" {
		b.WriteString("\n" + strings.TrimSpace(c.Discussion) + "\n")
	}
	return b.String()
}

// writeItem writes a two-column help entry, wrapping the description at 80
// columns like swift-argument-parser.
func writeItem(b *strings.Builder, label, text string) {
	const col, width = 26, 80
	line := "  " + label
	words := strings.Fields(text)
	if len(line) >= col-1 {
		b.WriteString(line + "\n")
		line = ""
	}
	cur := line + strings.Repeat(" ", col-len(line))
	empty := true
	for _, w := range words {
		if !empty && len(cur)+1+len(w) > width {
			b.WriteString(cur + "\n")
			cur = strings.Repeat(" ", col)
			empty = true
		}
		if !empty {
			cur += " "
		}
		cur += w
		empty = false
	}
	b.WriteString(strings.TrimRight(cur, " ") + "\n")
}
