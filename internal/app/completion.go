package app

import (
	"fmt"
	"sort"
	"strings"
)

// completionScript returns a shell completion script. Each shell walks the
// words typed so far, keeping those that extend a known command path (so
// positional arguments are skipped), then offers that path's subcommands or,
// for a leaf command, its options.
func completionScript(shell string) (string, error) {
	words := map[string][]string{}
	add := func(prefix, word string) {
		for _, w := range words[prefix] {
			if w == word {
				return
			}
		}
		words[prefix] = append(words[prefix], word)
	}
	for _, c := range commands {
		f := strings.Fields(c.Path)
		for i := range f {
			add(strings.Join(f[:i], " "), f[i])
		}
		for _, fl := range c.allFlags() {
			add(c.Path, "--"+fl.Name)
		}
	}
	add("", "help")
	paths := make([]string, 0, len(words))
	for p := range words {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	var known []string
	for _, p := range paths {
		if p != "" {
			known = append(known, fmt.Sprintf("%q", p))
		}
	}

	// Shared POSIX-ish helpers; valid in both bash and zsh. The variable
	// is named p because $path is special in zsh.
	var helpers strings.Builder
	helpers.WriteString("_mochicli_words() {\n  case \"$1\" in\n")
	for _, p := range paths {
		fmt.Fprintf(&helpers, "    %q) echo %q ;;\n", p, strings.Join(words[p], " "))
	}
	helpers.WriteString("  esac\n}\n_mochicli_known() {\n  case \"$1\" in\n    " + strings.Join(known, "|") + ") return 0 ;;\n  esac\n  return 1\n}\n")

	switch shell {
	case "bash":
		return helpers.String() + `_mochicli() {
  local cur=${COMP_WORDS[COMP_CWORD]} p="" w i
  for ((i = 1; i < COMP_CWORD; i++)); do
    w=${COMP_WORDS[i]}
    case $w in -*) continue ;; esac
    if _mochicli_known "${p:+$p }$w"; then p="${p:+$p }$w"; fi
  done
  COMPREPLY=($(compgen -W "$(_mochicli_words "$p")" -- "$cur"))
}
complete -F _mochicli mochicli
`, nil
	case "zsh":
		return "#compdef mochicli\n" + helpers.String() + `_mochicli() {
  local p="" w i
  for ((i = 2; i < CURRENT; i++)); do
    w=${words[i]}
    [[ $w == -* ]] && continue
    if _mochicli_known "${p:+$p }$w"; then p="${p:+$p }$w"; fi
  done
  compadd -- ${=$(_mochicli_words "$p")}
}
if [[ $zsh_eval_context[-1] == loadautofunc ]]; then
  _mochicli "$@"
else
  compdef _mochicli mochicli
fi
`, nil
	case "fish":
		var b strings.Builder
		b.WriteString("complete -c mochicli -f\nset -g __mochicli_known " + strings.Join(known, " ") + "\n")
		b.WriteString(`function __mochicli_path
    set -l p ""
    for w in (commandline -opc)[2..-1]
        string match -q -- '-*' $w; and continue
        set -l next (string trim -- "$p $w")
        contains -- $next $__mochicli_known; and set p $next
    end
    echo $p
end
`)
		for _, p := range paths {
			for _, w := range words[p] {
				if strings.HasPrefix(w, "--") {
					fmt.Fprintf(&b, "complete -c mochicli -n 'test \"$(__mochicli_path)\" = %q' -l %s\n", p, strings.TrimPrefix(w, "--"))
				} else {
					fmt.Fprintf(&b, "complete -c mochicli -n 'test \"$(__mochicli_path)\" = %q' -a %s\n", p, w)
				}
			}
		}
		return b.String(), nil
	}
	return "", usageErr("unknown shell %q: want zsh, bash or fish", shell)
}
