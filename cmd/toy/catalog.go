package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"

	"golang.org/x/term"

	"github.com/Cirraya-LLC/toy/internal/index"
	"github.com/Cirraya-LLC/toy/internal/platform"
	"github.com/Cirraya-LLC/toy/internal/ref"
	"github.com/Cirraya-LLC/toy/internal/store"
	"github.com/Cirraya-LLC/toy/internal/ui"
)

// Resolve aliases, repeated lookups and batch operations against one immutable
// snapshot. Direct host and URL routes never trigger a fetch.
type snapshotKey struct{}
type indexLoader func() ([]*index.Index, error)

func withIndexes(ctx context.Context, st *store.Store, cfg store.Config) context.Context {
	if ctx.Value(snapshotKey{}) != nil {
		return ctx
	}
	load := sync.OnceValues(func() ([]*index.Index, error) { return readIndexes(ctx, st, cfg) })
	return context.WithValue(ctx, snapshotKey{}, indexLoader(load))
}

func loadIndexes(ctx context.Context, st *store.Store, cfg store.Config) ([]*index.Index, error) {
	if load, ok := ctx.Value(snapshotKey{}).(indexLoader); ok {
		return load()
	}
	return readIndexes(ctx, st, cfg)
}

// The short form belongs only at the CLI boundary. It must never be accepted
// inside an index record, manifest, or import file as a source address.
func cliRef(ctx context.Context, st *store.Store, cfg store.Config, arg string, installed, prompt bool) (ref.Ref, error) {
	r, err := ref.Parse(arg)
	if err == nil || strings.ContainsAny(arg, ":/") {
		return r, err
	}
	short, parseErr := ref.Parse("short/" + arg)
	if parseErr != nil {
		return r, err
	}
	if installed {
		m, findErr := st.FindByName(short.Repo)
		if findErr == nil {
			r, err = ref.Parse(manifestRef(m))
			if err == nil {
				r.Version = short.Version
			}
			return r, err
		}
		if !errors.Is(findErr, store.ErrNotInstalled) {
			return r, findErr
		}
	}
	if len(cfg.Indexes) == 0 {
		return r, fmt.Errorf("no index is configured to resolve %q; use a host reference such as github:owner/repo", arg)
	}
	idxs, err := loadIndexes(ctx, st, cfg)
	if err != nil {
		return r, err
	}
	// An unavailable index may contain another exact hit.
	if len(idxs) != len(cfg.Indexes) {
		return r, fmt.Errorf("cannot resolve %q while an index is unavailable; spell out owner/repo", arg)
	}
	var choices []string
	for _, hit := range index.Search(idxs, short.Repo, 0) {
		if hit.ExactName(short.Repo) {
			choices = append(choices, hit.Entry.ID)
		}
	}
	if len(choices) == 0 {
		return r, fmt.Errorf("no command or package named %q; try toy search %s", short.Repo, short.Repo)
	}
	n := 0
	if len(choices) > 1 {
		if !prompt || !interactive() {
			return r, fmt.Errorf("%q is ambiguous; use one of these full IDs: %s", short.Repo, strings.Join(choices, ", "))
		}
		ui.Info("Several packages match %q:", short.Repo)
		for i, id := range choices {
			ui.Info("  %d. %s", i+1, id)
		}
		ui.Info("Enter a number, or press Return to cancel:")
		line, readErr := bufio.NewReader(os.Stdin).ReadString('\n')
		pick, convErr := strconv.Atoi(strings.TrimSpace(line))
		if readErr != nil || convErr != nil || pick < 1 || pick > len(choices) {
			return r, errors.New("no package selected")
		}
		n = pick - 1
	}
	r, err = ref.Parse(choices[n])
	r.Version = short.Version
	if err == nil {
		ui.Info("%s → %s", arg, r.String())
	}
	return r, err
}

func interactive() bool { return ui.IsTTY() && term.IsTerminal(int(os.Stdin.Fd())) }

func manifestRef(m store.Manifest) string {
	if m.IndexID != "" {
		return m.IndexID
	}
	return m.ID
}

type catalogFilter struct {
	platform, category string
	candidates         []string
}

func (f *catalogFilter) flags(fs *flag.FlagSet) {
	fs.StringVar(&f.platform, "platform", "", "current, linux, darwin, or a platform key such as linux/amd64")
	fs.StringVar(&f.category, "category", "", "one of "+strings.Join(index.Categories(), ", "))
}

var platformFilter = regexp.MustCompile("^(linux|darwin)(/[a-z0-9_]+(/[a-z0-9_]+)?)?$")

func (f *catalogFilter) validate() error {
	f.platform = strings.ToLower(f.platform)
	switch f.platform {
	case "":
	case "macos":
		f.platform = "darwin"
	case "current":
		f.candidates = platform.Candidates()
		f.platform = ""
	default:
		if !platformFilter.MatchString(f.platform) {
			return fmt.Errorf("unknown platform %q; try current, linux or darwin/arm64", f.platform)
		}
	}
	if f.category != "" && !slices.Contains(index.Categories(), f.category) {
		return fmt.Errorf("unknown category %q; choose %s", f.category, strings.Join(index.Categories(), ", "))
	}
	return nil
}

func (f catalogFilter) filter(results []index.Result) []index.Result {
	return slices.DeleteFunc(results, func(r index.Result) bool {
		return !r.Facts.MatchesPlatform(f.platform, f.candidates) || f.category != "" && !slices.Contains(r.Facts.Categories, f.category)
	})
}
