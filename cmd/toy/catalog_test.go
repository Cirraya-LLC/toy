package main

import (
	"context"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/Cirraya-LLC/toy/internal/index"
)

func TestCommandAliasEndToEnd(t *testing.T) {
	e := inlSetup(t)
	e.publishBare(t, "alice", "tool", "v1.0.0")
	e.write(t, index.Entry{ID: "alice/tool", Source: "fake:alice/tool", Toyfile: inlToyfile("shortx")})
	if err := runInstall(t.Context(), []string{"SHORTX@v1.0.0"}); err != nil {
		t.Fatal(err)
	}
	m := inlManifest(t, e.home, "fake:alice/tool")
	if m.IndexID != "alice/tool" || m.Tag != "v1.0.0" {
		t.Fatal(m)
	}
	if err := runInfo(t.Context(), []string{"shortx"}); err != nil {
		t.Fatal(err)
	}
}

func TestAliasesRejectAmbiguityAndPartialMatches(t *testing.T) {
	e := inlSetup(t)
	a := index.Entry{ID: "alice/tool", Source: "fake:alice/tool", Toyfile: inlToyfile("tv")}
	b := index.Entry{ID: "bob/tv", Source: "fake:bob/tv", Toyfile: inlToyfile("tidy-viewer")}
	idx := index.Index{Version: 1, Packages: []index.Entry{b, a}}
	raw, err := idx.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(e.idx, raw, 0600); err != nil {
		t.Fatal(err)
	}
	st, cfg, err := openStore()
	if err != nil {
		t.Fatal(err)
	}
	ctx := withIndexes(context.Background(), st, cfg)
	if _, err := cliRef(ctx, st, cfg, "tv", false, false); err == nil || !strings.Contains(err.Error(), "alice/tool, bob/tv") {
		t.Fatal(err)
	}
	e.write(t, a)
	if _, err := cliRef(ctx, st, cfg, "tv", false, false); err == nil {
		t.Fatal("short names must use one consistent snapshot")
	}
	for _, q := range []string{"too", "alice", "../tv", "tv@..", "tv@", "tv@a/b"} {
		if _, err := cliRef(ctx, st, cfg, q, false, false); err == nil {
			t.Fatal(q)
		}
	}
}

func TestCommandRankingAndFilter(t *testing.T) {
	i := &index.Index{Packages: []index.Entry{
		{ID: "rg/toy", Desc: "rg search", Installs: 9000},
		{ID: "app/rg"},
		{ID: "BurntSushi/ripgrep", Toyfile: inlToyfile("rg"), Desc: "search files"},
		{ID: "d/other", Toyfile: "name='tool'\n[script]\nhello='script.py'\n"},
	}}
	results := index.Search([]*index.Index{i}, "Rg", 0)
	if len(results) != 3 || results[0].Entry.ID != "BurntSushi/ripgrep" {
		t.Fatal(results)
	}
	f := catalogFilter{platform: "current", category: "files"}
	if err := f.validate(); err != nil {
		t.Fatal(err)
	}
	if got := f.filter(slices.Clone(results)); len(got) != 1 || got[0].Entry.ID != "BurntSushi/ripgrep" {
		t.Fatal(got)
	}
	if got := (catalogFilter{platform: "darwin/other"}).filter(index.Search([]*index.Index{i}, "", 0)); len(got) != 1 || !got[0].Facts.Script {
		t.Fatal(got)
	}
	for _, bad := range []catalogFilter{{platform: "bad"}, {category: "oops"}} {
		if err := bad.validate(); err == nil {
			t.Fatal(bad)
		}
	}
}
