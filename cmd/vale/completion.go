package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"github.com/spf13/pflag"

	"github.com/vale-cli/vale/v3/internal/core"
)

func init() {
	commands["completion"] = command{
		Run:     completion,
		Summary: "Print a shell's completion script.",
		Usage:   "completion <bash|zsh|fish|powershell>",
		Detail: "Prints a script that completes Vale's commands, flags, and the\n" +
			"values of --output and --minAlertLevel. Load it from the shell's\n" +
			"startup file:\n\n" +
			"\tbash:        eval \"$(vale completion bash)\"\n" +
			"\tzsh:         source <(vale completion zsh)\n" +
			"\tfish:        vale completion fish | source\n" +
			"\tpowershell:  vale completion powershell | Out-String | Invoke-Expression",
	}
}

// flagValues are the flags whose value is one of a few words.
var flagValues = map[string][]string{
	"output":        {"CLI", "line", "JSON"},
	"minAlertLevel": {"suggestion", "warning", "error"},
}

// A completed is a command or a flag as a completion script lists it.
type completed struct {
	name, short, about string
	// values are the words a flag's value is one of, and takesValue is
	// false for a switch.
	values     []string
	takesValue bool
}

// completedCommands and completedFlags are what `vale --help` lists, so a
// script never offers what the help leaves out.
func completedCommands() []completed {
	var out []completed
	for name, cmd := range commands {
		if !cmd.Hidden {
			out = append(out, completed{name: name, about: cmd.Summary})
		}
	}
	slices.SortFunc(out, func(a, b completed) int { return strings.Compare(a.name, b.name) })
	return out
}

func completedFlags() []completed {
	var out []completed
	pflag.VisitAll(func(f *pflag.Flag) {
		if core.StringInSlice(f.Name, hidden) {
			return
		}
		out = append(out, completed{
			name:       f.Name,
			short:      f.Shorthand,
			about:      strings.ReplaceAll(f.Usage, "`", ""),
			values:     flagValues[f.Name],
			takesValue: f.Value.Type() != "bool",
		})
	})
	return out
}

var completionScripts = map[string]func(io.Writer, []completed, []completed){
	"bash":       bashCompletion,
	"zsh":        zshCompletion,
	"fish":       fishCompletion,
	"powershell": powershellCompletion,
}

func completion(args []string, _ *core.CLIFlags) error {
	if len(args) == 1 {
		if script, found := completionScripts[strings.ToLower(args[0])]; found {
			script(os.Stdout, completedCommands(), completedFlags())
			return nil
		}
	}
	return core.NewUsageError("completion", errors.New("one shell expected: bash, zsh, fish, or powershell"))
}

func names(items []completed, prefix string) string {
	out := make([]string, 0, len(items))
	for _, item := range items {
		out = append(out, prefix+item.name)
	}
	return strings.Join(out, " ")
}

func bashCompletion(w io.Writer, cmds, flags []completed) {
	var values strings.Builder
	for _, f := range flags {
		if len(f.values) == 0 {
			continue
		}
		// An output style is also a template file.
		files := ""
		if f.name == "output" {
			files = ` $(compgen -f -- "$cur")`
		}
		fmt.Fprintf(&values, "        --%s)\n            COMPREPLY=($(compgen -W %q -- \"$cur\")%s)\n            return ;;\n",
			f.name, strings.Join(f.values, " "), files)
	}
	short := ""
	for _, f := range flags {
		if f.short != "" {
			short += " -" + f.short
		}
	}
	fmt.Fprintf(w, `# bash completion for vale
_vale() {
    local cur prev
    cur="${COMP_WORDS[COMP_CWORD]}"
    prev="${COMP_WORDS[COMP_CWORD-1]}"

    # '--flag=value' arrives as three words where '=' breaks them.
    if [[ "$cur" == "=" ]]; then
        cur=""
    elif [[ "$prev" == "=" && $COMP_CWORD -ge 2 ]]; then
        prev="${COMP_WORDS[COMP_CWORD-2]}"
    fi

    case "$prev" in
%s        help)
            COMPREPLY=($(compgen -W %q -- "$cur"))
            return ;;
    esac

    if [[ "$cur" == -* ]]; then
        COMPREPLY=($(compgen -W %q -- "$cur"))
        return
    fi

    COMPREPLY=($(compgen -f -- "$cur"))
    if [[ $COMP_CWORD -eq 1 ]]; then
        COMPREPLY+=($(compgen -W %q -- "$cur"))
    fi
}
complete -o filenames -F _vale vale
`, values.String(), names(cmds, ""), names(flags, "--")+short, names(cmds, "")+" help")
}

// zshQuote makes text safe inside a single-quoted `_arguments` spec.
func zshQuote(s string) string {
	return strings.NewReplacer(`'`, `'\''`, `[`, `\[`, `]`, `\]`, `:`, `\:`).Replace(s)
}

func zshCompletion(w io.Writer, cmds, flags []completed) {
	fmt.Fprint(w, "#compdef vale\n\n_vale() {\n    local -a commands\n    commands=(\n")
	for _, c := range cmds {
		fmt.Fprintf(w, "        '%s:%s'\n", c.name, zshQuote(c.about))
	}
	fmt.Fprint(w, "    )\n\n    local state\n    _arguments -s \\\n")
	for _, f := range flags {
		about := zshQuote(f.about)
		switch {
		case f.short != "":
			fmt.Fprintf(w, "        '(-%s --%s)'{-%s,--%s}'[%s]' \\\n", f.short, f.name, f.short, f.name, about)
		case len(f.values) > 0:
			fmt.Fprintf(w, "        '--%s=[%s]:value:(%s)' \\\n", f.name, about, strings.Join(f.values, " "))
		case f.takesValue:
			fmt.Fprintf(w, "        '--%s=[%s]:value:_files' \\\n", f.name, about)
		default:
			fmt.Fprintf(w, "        '--%s[%s]' \\\n", f.name, about)
		}
	}
	fmt.Fprint(w, `        '1: :->first' \
        '*: :_files'

    if [[ $state == first ]]; then
        _describe -t commands 'command' commands
        _files
    fi
}

if [[ "${funcstack[1]}" == "_vale" ]]; then
    _vale "$@"
else
    compdef _vale vale
fi
`)
}

func fishQuote(s string) string {
	return strings.NewReplacer(`\`, `\\`, `'`, `\'`).Replace(s)
}

func fishCompletion(w io.Writer, cmds, flags []completed) {
	fmt.Fprintln(w, "# fish completion for vale")
	for _, c := range cmds {
		fmt.Fprintf(w, "complete -c vale -n __fish_use_subcommand -a %s -d '%s'\n", c.name, fishQuote(c.about))
	}
	for _, f := range flags {
		line := "complete -c vale -l " + f.name
		if f.short != "" {
			line += " -s " + f.short
		}
		switch {
		case len(f.values) > 0:
			line += fmt.Sprintf(" -r -a '%s'", strings.Join(f.values, " "))
		case f.takesValue:
			line += " -r"
		}
		fmt.Fprintf(w, "%s -d '%s'\n", line, fishQuote(f.about))
	}
}

func psQuote(s string) string {
	return strings.ReplaceAll(s, `'`, `''`)
}

func powershellCompletion(w io.Writer, cmds, flags []completed) {
	fmt.Fprint(w, `# PowerShell completion for vale
Register-ArgumentCompleter -Native -CommandName vale -ScriptBlock {
    param($wordToComplete, $commandAst, $cursorPosition)

    $items = @(
`)
	for _, f := range flags {
		fmt.Fprintf(w, "        @{ Text = '--%s'; Kind = 'ParameterName'; About = '%s' }\n", f.name, psQuote(f.about))
	}
	fmt.Fprint(w, "    )\n    $commands = @(\n")
	for _, c := range cmds {
		fmt.Fprintf(w, "        @{ Text = '%s'; Kind = 'ParameterValue'; About = '%s' }\n", c.name, psQuote(c.about))
	}
	fmt.Fprint(w, "    )\n    $values = @{\n")
	for _, f := range flags {
		if len(f.values) > 0 {
			fmt.Fprintf(w, "        '--%s' = @('%s')\n", f.name, strings.Join(f.values, "', '"))
		}
	}
	fmt.Fprint(w, `    }

    $words = @($commandAst.CommandElements | ForEach-Object { $_.ToString() })
    $previous = if ($wordToComplete) { $words[-2] } else { $words[-1] }

    if ($values.ContainsKey($previous)) {
        $values[$previous] | Where-Object { $_ -like "$wordToComplete*" } | ForEach-Object {
            [System.Management.Automation.CompletionResult]::new($_, $_, 'ParameterValue', $_)
        }
        return
    }

    # A command is the first word; anywhere else, with no match here,
    # PowerShell completes a path.
    $first = ($words.Count -le 1) -or ($words.Count -eq 2 -and $wordToComplete)
    if ($first -and -not $wordToComplete.StartsWith('-')) {
        $items = $commands
    } elseif (-not $wordToComplete.StartsWith('-')) {
        return
    }

    $items | Where-Object { $_.Text -like "$wordToComplete*" } | ForEach-Object {
        [System.Management.Automation.CompletionResult]::new($_.Text, $_.Text, $_.Kind, $_.About)
    }
}
`)
}
