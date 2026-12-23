// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package autocomplete

// Every script asks vgo what fits, so the shells cannot offer different things
// and the command table is read in one place (see answer). A script only gives
// the words to vgo and the answer to the shell. Two rules hold in all of them:
//
//   - The vgo that is asked is the one on the PATH, never the program whose name
//     was typed: pressing Tab after "./vgo" must not run a file of the project.
//   - The answer is data. It is never evaluated, and a word is quoted for the
//     command line by the shell's own means.

const bashScript = `# bash completion for vgo. Made by "vgo autocomplete script bash"; do not edit.
_vgo() {
    # bash splits words at "=" and ":" too. Put them together again: a new word
    # starts only after a space.
    local line=${COMP_LINE:0:COMP_POINT} n=0 i rest part=""
    local -a words
    words=("")
    line=${line#*"${COMP_WORDS[0]}"}
    for ((i = 1; i <= COMP_CWORD; i++)); do
        rest=${line#"${line%%[![:space:]]*}"}
        if [[ $rest != "$line" ]]; then
            n=$((n + 1))
            words[n]=""
        fi
        part=${COMP_WORDS[i]}
        if ((i == COMP_CWORD)); then
            part=$rest
        fi
        words[n]+=$part
        line=${rest#"$part"}
    done
    # bash replaces only the last part. What stands before it stays.
    if [[ $part == [=:]* ]]; then
        part=""
    fi
    local typed=${words[n]}
    local kept=${typed%"$part"} answer word
    if [[ $kept == *[\'\"\\]* ]]; then
        return
    fi
    COMPREPLY=()
    while IFS= read -r answer; do
        if [[ $answer == files ]]; then
            return
        fi
        word=${answer%%$'\t'*}
        word=${word#"$kept"}
        case $part in
        # Between quotes only a word that needs no more quoting can be put in.
        \'*) [[ $word == *\'* ]] || COMPREPLY+=("$word") ;;
        \"*) [[ $word == *[\"\$\` + "`" + `\\!]* ]] || COMPREPLY+=("$word") ;;
        *)
            printf -v word %q "$word"
            # bash 3, which macOS has, leaves a home folder sign unquoted.
            if [[ $word == '~'* ]]; then
                word="\\$word"
            fi
            COMPREPLY+=("$word")
            ;;
        esac
    done < <(command vgo autocomplete complete bash -- "${words[@]:1}" 2>/dev/null)
    if ((${#COMPREPLY[@]} == 0)); then
        # A name is wanted here, not a file. bash 3 has no compopt.
        compopt +o default 2>/dev/null
    fi
}
complete -o default -F _vgo vgo vgo.exe
`

const zshScript = `#compdef vgo vgo.exe
# zsh completion for vgo. Made by "vgo autocomplete script zsh"; do not edit.
_vgo() {
    local -a before matches shown
    local answer word desc
    if ((CURRENT > 2)); then
        before=("${(@Q)words[2,CURRENT-1]}")
    fi
    while IFS= read -r answer; do
        if [[ $answer == files ]]; then
            _files
            return
        fi
        word=${answer%%$'\t'*}
        desc=${answer#*$'\t'}
        matches+=("$word")
        shown+=("$word${desc:+  -- $desc}")
    done < <(command vgo autocomplete complete zsh -- "${before[@]}" "${(Q)PREFIX}" 2>/dev/null)
    # compadd quotes what it puts on the command line.
    compadd -l -d shown -a matches
}
if (($+functions[compdef])); then
    compdef _vgo vgo vgo.exe
else
    autoload -Uz compinit && compinit && compdef _vgo vgo vgo.exe
fi
`

const fishScript = `# fish completion for vgo. Made by "vgo autocomplete script fish"; do not edit.
function __vgo_complete
    set -l words (commandline -opc)
    set -e words[1]
    set -l current (commandline -ct)
    set -l answer (command vgo autocomplete complete fish -- $words "$current" 2>/dev/null)
    if test "$answer" = files
        __fish_complete_path "$current"
    else if set -q answer[1]
        # fish quotes what it puts on the command line.
        printf '%s\n' $answer
    end
end
complete -c vgo -e
complete -c vgo.exe -e
complete -c vgo -c vgo.exe -f -a '(__vgo_complete)'
`

const powershellScript = `# PowerShell completion for vgo. Made by "vgo autocomplete script powershell"; do not edit.
Register-ArgumentCompleter -Native -CommandName 'vgo', 'vgo.exe' -ScriptBlock {
    param($wordToComplete, $commandAst, $cursorPosition)
    $vgo = Get-Command vgo -CommandType Application -ErrorAction SilentlyContinue | Select-Object -First 1
    if (-not $vgo) { return }
    $words = @($commandAst.CommandElements | Select-Object -Skip 1 |
        Where-Object { $_.Extent.EndOffset -lt $cursorPosition } | ForEach-Object {
            if ($_ -is [System.Management.Automation.Language.StringConstantExpressionAst]) { $_.Value } else { $_.Extent.Text }
        })
    $words += "$wordToComplete".Trim("'", '"')
    $line = [Convert]::ToBase64String([Text.Encoding]::UTF8.GetBytes($words -join [string][char]0))
    foreach ($answer in @(& $vgo.Source autocomplete complete powershell $line 2>$null)) {
        $item = ConvertFrom-Json $answer
        $text = $item.w
        if ($text -cmatch '[^A-Za-z0-9_./=+-]') {
            $text = "'" + [System.Management.Automation.Language.CodeGeneration]::EscapeSingleQuotedStringContent($text) + "'"
        }
        $kind = if ($item.w.StartsWith('-')) { 'ParameterName' } else { 'ParameterValue' }
        $tip = if ($item.d) { $item.d } else { $item.w }
        [System.Management.Automation.CompletionResult]::new($text, $item.w, $kind, $tip)
    }
}
`
