package main

import (
	"context"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/Cirraya-LLC/toy/internal/index"
	"github.com/Cirraya-LLC/toy/internal/store"
)

var completionScripts = map[string]string{
	"bash": `_toy_complete() {
    local word
    COMPREPLY=()
    while IFS= read -r word; do
        [[ $word == "${COMP_WORDS[COMP_CWORD]}"* ]] && COMPREPLY+=("$word")
    done < <(command toy __complete "${COMP_WORDS[@]:1:COMP_CWORD-1}" 2>/dev/null)
    return 0
}
complete -o default -F _toy_complete toy
`,
	"zsh": `#compdef toy
_toy() {
    local -a choices
    choices=("${(@f)$(command toy __complete "${(@)words[2,CURRENT-1]}" 2>/dev/null)}")
    compadd -- "${choices[@]}"
}
if [[ $funcstack[1] == _toy ]]; then _toy; else compdef _toy toy; fi
`,
	"fish": `function __toy_complete
    set -l words (commandline -opc)
    command toy __complete $words[2..-1] 2>/dev/null
end
complete -c toy -f -a '(__toy_complete)'
`,
}

func runCompletion(_ context.Context, args []string) error {
	if len(args) != 1 {
		return errUsage
	}
	script, ok := completionScripts[args[0]]
	if !ok {
		return errUsage
	}
	_, err := fmt.Print(script)
	return err
}

var completionWord = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.+/-]*$`)
var optionWord = regexp.MustCompile(`--[a-z][a-z-]*`)

// Tab completion reads only local state, never a network or an installer.
// Return a restricted alphabet even when a cached index contains shell syntax.
func complete(args []string) {
	if len(args) == 0 {
		for _, cmd := range commands() {
			fmt.Println(cmd.name)
		}
		fmt.Println("help\nversion")
		return
	}
	switch args[len(args)-1] {
	case "--kind":
		fmt.Println("recommend\nproblem\ndelist")
		return
	case "--collection":
		fmt.Println("all\nnew\npicks\ngems\ntested")
		return
	case "--category":
		fmt.Println(strings.Join(index.Categories(), "\n"))
		return
	case "--platform":
		fmt.Println("current\nlinux\nlinux/amd64\nlinux/arm64\ndarwin\ndarwin/amd64\ndarwin/arm64")
		return
	case "--version", "--jobs", "--limit":
		return
	}
	for _, cmd := range commands() {
		if args[0] == cmd.name {
			for _, opt := range optionWord.FindAllString(cmd.usage, -1) {
				fmt.Println(opt)
			}
		}
	}
	switch args[0] {
	case "completion":
		fmt.Println("bash\nzsh\nfish")
		return
	case "index":
		fmt.Println("add\nrm\nlist")
		return
	case "install", "info", "search", "claim", "feedback", "report", "explore", "health", "versions", "uninstall", "pin", "unpin", "update", "outdated", "rollback":
	default:
		return
	}
	home := os.Getenv("TOY_HOME")
	if home == "" {
		h, err := os.UserHomeDir()
		if err != nil {
			return
		}
		home = filepath.Join(h, ".toy")
	}
	if _, err := os.Stat(filepath.Join(home, "config.toml")); err != nil {
		return
	}
	st, err := store.Open(home)
	if err != nil {
		return
	}
	words := map[string]bool{}
	if args[0] == "install" || args[0] == "info" || args[0] == "search" || args[0] == "explore" || args[0] == "claim" || args[0] == "feedback" || args[0] == "report" || args[0] == "health" || args[0] == "versions" {
		cfg, err := st.LoadConfig()
		if err != nil {
			return
		}
		for _, spec := range cfg.Indexes {
			path := rsvIndexCache(st, spec.Name)
			data, err := os.ReadFile(path)
			if err != nil {
				continue
			}
			idx, _, err := index.Load(data, spec.Name)
			if err != nil {
				continue
			}
			for _, e := range idx.Packages {
				words[e.ID] = true
				for _, c := range e.Facts().Commands {
					words[c] = true
				}
			}
		}
	} else {
		installed, err := st.ListManifests()
		if err != nil {
			return
		}
		for _, m := range installed {
			words[m.Name] = true
			for _, c := range m.Links {
				words[filepath.Base(c)] = true
			}
		}
	}
	for _, w := range slices.Sorted(maps.Keys(words)) {
		if completionWord.MatchString(w) {
			fmt.Println(w)
		}
	}
}
