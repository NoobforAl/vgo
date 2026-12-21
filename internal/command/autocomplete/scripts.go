// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package autocomplete

import (
	"fmt"
	"strings"
)

// The scripts all work the same way. They collect the words before the one
// being completed, without flags and without the file name after --log-file,
// and join them with spaces. That is the path of a node: its words are offered,
// or its flags and the global flags when the word starts with "-". A path with
// no node gets the shell's own file name completion.

const header = "# %s completion for vgo. Made by \"vgo autocomplete script %s\"; do not edit.\n"

func bashScript(m model) string {
	var b strings.Builder
	fmt.Fprintf(&b, header, "bash", "bash")
	b.WriteString(`_vgo() {
    local cur=${COMP_WORDS[COMP_CWORD]} prev=${COMP_WORDS[COMP_CWORD-1]}
    if [[ $prev == --log-file ]]; then
        COMPREPLY=($(compgen -f -- "$cur"))
        return
    fi
    local path="" skip=0 i w
    for ((i = 1; i < COMP_CWORD; i++)); do
        w=${COMP_WORDS[i]}
        if ((skip)); then
            skip=0
            continue
        fi
        case $w in
        --log-file) skip=1 ;;
        -*) ;;
        *) path="${path:+$path }$w" ;;
        esac
    done
`)
	fmt.Fprintf(&b, "    local global=%s words=\"\" flags=\"\"\n", shQuote(joinWords(m.global)))
	b.WriteString("    case $path in\n")
	for _, n := range m.nodes {
		fmt.Fprintf(&b, "    %s)", shQuote(n.path))
		if len(n.words) > 0 {
			fmt.Fprintf(&b, " words=%s", shQuote(joinWords(n.words)))
		}
		if len(n.flags) > 0 {
			fmt.Fprintf(&b, " flags=%s", shQuote(joinWords(n.flags)))
		}
		b.WriteString(" ;;\n")
	}
	b.WriteString(`    esac
    if [[ $cur == -* ]]; then
        COMPREPLY=($(compgen -W "$flags $global" -- "$cur"))
    else
        COMPREPLY=($(compgen -W "$words" -- "$cur"))
    fi
}
complete -o default -F _vgo vgo vgo.exe
`)
	return b.String()
}

func zshScript(m model) string {
	var b strings.Builder
	b.WriteString("#compdef vgo vgo.exe\n")
	fmt.Fprintf(&b, header, "zsh", "zsh")
	b.WriteString(`_vgo() {
    local -a choices flags global
    local vpath="" skip=0 i w
    if [[ ${words[CURRENT-1]} == --log-file ]]; then
        _files
        return
    fi
    for ((i = 2; i < CURRENT; i++)); do
        w=${words[i]}
        if ((skip)); then
            skip=0
            continue
        fi
        case $w in
        --log-file) skip=1 ;;
        -*) ;;
        *) vpath="${vpath:+$vpath }$w" ;;
        esac
    done
`)
	fmt.Fprintf(&b, "    global=(%s)\n", zshItems(m.global))
	b.WriteString("    case $vpath in\n")
	for _, n := range m.nodes {
		fmt.Fprintf(&b, "    %s)", shQuote(n.path))
		if len(n.words) > 0 {
			fmt.Fprintf(&b, " choices=(%s)", zshItems(n.words))
		}
		if len(n.flags) > 0 {
			fmt.Fprintf(&b, " flags=(%s)", zshItems(n.flags))
		}
		b.WriteString(" ;;\n")
	}
	b.WriteString(`    esac
    if [[ ${words[CURRENT]} == -* ]]; then
        _describe -t options option flags -- global
    elif ((${#choices})); then
        _describe -t commands command choices
    else
        _files
    fi
}
if (($+functions[compdef])); then
    compdef _vgo vgo vgo.exe
else
    autoload -Uz compinit && compinit && compdef _vgo vgo vgo.exe
fi
`)
	return b.String()
}

func fishScript(m model) string {
	var b strings.Builder
	fmt.Fprintf(&b, header, "fish", "fish")
	b.WriteString(`function __vgo_path
    set -l out
    set -l skip 0
    set -l words (commandline -opc)
    set -e words[1]
    for w in $words
        if test $skip = 1
            set skip 0
            continue
        end
        switch $w
            case --log-file
                set skip 1
            case '-*'
            case '*'
                set -a out $w
        end
    end
    string join ' ' -- $out
end

function __vgo_at
    set -l p (__vgo_path)
    test "$p" = "$argv[1]"
end

complete -c vgo -e
complete -c vgo.exe -e
`)
	for _, f := range m.global {
		b.WriteString("complete -c vgo -c vgo.exe -l " + strings.TrimPrefix(f.word, "--"))
		if f.word == logFileFlag {
			b.WriteString(" -r -F")
		}
		b.WriteString(" -d " + fishQuote(f.desc) + "\n")
	}
	for _, n := range m.nodes {
		cond := fishQuote("__vgo_at " + fishQuote(n.path))
		for _, w := range n.words {
			fmt.Fprintf(&b, "complete -c vgo -c vgo.exe -n %s -f -a %s -d %s\n", cond, fishQuote(w.word), fishQuote(w.desc))
		}
		for _, f := range n.flags {
			fmt.Fprintf(&b, "complete -c vgo -c vgo.exe -n %s -l %s -d %s\n",
				cond, strings.TrimPrefix(f.word, "--"), fishQuote(f.desc))
		}
	}
	return b.String()
}

func powershellScript(m model) string {
	var b strings.Builder
	fmt.Fprintf(&b, header, "PowerShell", "powershell")
	b.WriteString("Register-ArgumentCompleter -Native -CommandName 'vgo', 'vgo.exe' -ScriptBlock {\n")
	b.WriteString("    param($wordToComplete, $commandAst, $cursorPosition)\n")
	fmt.Fprintf(&b, "    $global = @(%s)\n", psItems(m.global))
	b.WriteString("    $words = @{\n")
	for _, n := range m.nodes {
		if len(n.words) > 0 {
			fmt.Fprintf(&b, "        %s = @(%s)\n", psQuote(n.path), psItems(n.words))
		}
	}
	b.WriteString("    }\n    $flags = @{\n")
	for _, n := range m.nodes {
		fmt.Fprintf(&b, "        %s = @(%s)\n", psQuote(n.path), psItems(n.flags))
	}
	b.WriteString(`    }
    $before = @($commandAst.CommandElements | Select-Object -Skip 1 |
        Where-Object { $_.Extent.EndOffset -lt $cursorPosition } | ForEach-Object { $_.Extent.Text })
    if ($before.Count -gt 0 -and $before[-1] -eq '--log-file') { return }
    $path = @()
    $skip = $false
    foreach ($w in $before) {
        if ($skip) { $skip = $false; continue }
        if ($w -eq '--log-file') { $skip = $true; continue }
        if ($w.StartsWith('-')) { continue }
        $path += $w
    }
    $path = $path -join ' '
    if ($wordToComplete.StartsWith('-')) {
        if (-not $flags.ContainsKey($path)) { $candidates = $global } else { $candidates = $flags[$path] + $global }
        $kind = 'ParameterName'
    } elseif ($words.ContainsKey($path)) {
        $candidates = $words[$path]
        $kind = 'ParameterValue'
    } else {
        return
    }
    foreach ($c in $candidates) {
        if ($c.w.StartsWith($wordToComplete, [StringComparison]::OrdinalIgnoreCase)) {
            [System.Management.Automation.CompletionResult]::new($c.w, $c.w, $kind, $c.d)
        }
    }
}
`)
	return b.String()
}

func joinWords(items []item) string {
	words := make([]string, len(items))
	for i, it := range items {
		words[i] = it.word
	}
	return strings.Join(words, " ")
}

// shQuote quotes s for bash, zsh and fish: inside single quotes only the quote
// itself needs care.
func shQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// fishQuote quotes s for fish, where a backslash inside single quotes escapes
// a quote or another backslash.
func fishQuote(s string) string {
	return "'" + strings.NewReplacer(`\`, `\\`, "'", `\'`).Replace(s) + "'"
}

// zshItems are "word:description" entries for _describe, which splits at the
// first colon that is not escaped.
func zshItems(items []item) string {
	parts := make([]string, len(items))
	for i, it := range items {
		parts[i] = shQuote(strings.ReplaceAll(it.word, ":", `\:`) + ":" + it.desc)
	}
	return strings.Join(parts, " ")
}

func psQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "''") + "'"
}

// psItems are tables of word and tooltip; a table, unlike a pair, is not
// flattened into the list that holds it. A tooltip may not be empty.
func psItems(items []item) string {
	parts := make([]string, len(items))
	for i, it := range items {
		desc := it.desc
		if desc == "" {
			desc = it.word
		}
		parts[i] = "@{w = " + psQuote(it.word) + "; d = " + psQuote(desc) + "}"
	}
	return strings.Join(parts, ", ")
}
