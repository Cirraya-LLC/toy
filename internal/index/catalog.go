package index

import (
	_ "embed"
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"unicode"

	"github.com/Cirraya-LLC/toy/internal/toyfile"
)

// The page builder reads the same hints. Categories are for browsing only.
// Never use descriptions, tags or popularity to select an install target.
//
//go:embed categories.json
var categoryData []byte

var categories = func() map[string][]string {
	var tags map[string][]string
	if err := json.Unmarshal(categoryData, &tags); err != nil {
		panic(err)
	}
	return tags
}()

func Categories() []string {
	return append(slices.Sorted(maps.Keys(categories)), "other")
}

// Facts contains only claims available from the local index. A pointer entry
// has no declared commands or platforms until its upstream file is read.
type Facts struct {
	Name       string
	Commands   []string
	Platforms  []string
	Script     bool
	Categories []string
}

func (e Entry) Facts() Facts {
	var f Facts
	if e.Toyfile != "" {
		if tf, err := toyfile.ParseFrom([]byte(e.Toyfile), toyfile.OriginIndex); err == nil {
			f.Name = tf.Name
			f.Script = tf.IsScript()
			commands := tf.Bin
			if f.Script {
				commands = tf.Script
			}
			f.Commands = slices.Sorted(maps.Keys(commands))
			f.Platforms = tf.Platforms()
		}
	}
	_, repo, _ := strings.Cut(e.ID, "/")
	words := map[string]bool{}
	for _, w := range strings.FieldsFunc(strings.ToLower(repo+" "+e.Desc+" "+strings.Join(e.Tags, " ")), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	}) {
		words[w] = true
	}
	for k, terms := range categories {
		if slices.ContainsFunc(terms, func(term string) bool { return words[term] }) {
			f.Categories = append(f.Categories, k)
		}
	}
	if len(f.Categories) == 0 {
		f.Categories = []string{"other"}
	}
	slices.Sort(f.Categories)
	return f
}

// MatchesPlatform accepts exact candidates (for the current machine) or a
// prefix such as linux/arm64 (for browsing builds, including libc variants).
func (f Facts) MatchesPlatform(prefix string, candidates []string) bool {
	if f.Script || (prefix == "" && len(candidates) == 0) {
		return true
	}
	for _, p := range f.Platforms {
		if slices.Contains(candidates, p) || prefix != "" && (p == prefix || strings.HasPrefix(p, prefix+"/")) {
			return true
		}
	}
	return false
}

func (r Result) ExactName(name string) bool {
	_, repo, _ := strings.Cut(r.Entry.ID, "/")
	return strings.EqualFold(repo, name) || r.Facts.exactCommand(name) || strings.EqualFold(r.Facts.Name, name)
}

func (f Facts) exactCommand(name string) bool {
	return slices.ContainsFunc(f.Commands, func(c string) bool { return strings.EqualFold(c, name) })
}
