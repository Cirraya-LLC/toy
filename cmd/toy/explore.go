package main

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/Cirraya-LLC/toy/internal/index"
	"github.com/Cirraya-LLC/toy/internal/store"
	"github.com/Cirraya-LLC/toy/internal/ui"
)

type catalogNote struct {
	Added    string `json:"added_at,omitempty"`
	Featured bool   `json:"featured,omitempty"`
}

type exploreHit struct {
	ID         string   `json:"id"`
	Source     string   `json:"source"`
	Index      string   `json:"index"`
	Desc       string   `json:"desc"`
	Commands   []string `json:"commands,omitempty"`
	Platforms  []string `json:"platforms,omitempty"`
	Tested     []string `json:"tested,omitempty"`
	Categories []string `json:"categories"`
	Packaging  string   `json:"packaging_from"`
	Stars      int      `json:"stars,omitempty"`
	catalogNote
}

func readNotes(ctx context.Context, cfg store.Config, name string) (map[string]catalogNote, error) {
	var file struct {
		Version  int                    `json:"version"`
		Packages map[string]catalogNote `json:"packages"`
	}
	b, err := readIndexData(ctx, cfg, name, "catalog.json")
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(b, &file); err == nil && file.Version == 1 {
		return file.Packages, nil
	}
	return nil, fmt.Errorf("no catalog metadata for index %s", name)
}

func runExplore(ctx context.Context, args []string) error {
	fs := qryFlags("explore")
	var filter catalogFilter
	filter.flags(fs)
	collection := fs.String("collection", "all", "all, new, picks, gems or tested")
	limit := fs.Int("limit", 0, "maximum results (0 for all)")
	asJSON := fs.Bool("json", false, "write the catalog as JSON")
	plain := fs.Bool("plain", false, "print a table even on a terminal")
	if err := insParseFlags(fs, args); err != nil {
		return err
	}
	if err := filter.validate(); err != nil {
		return err
	}
	if *limit < 0 || !slices.Contains([]string{"all", "new", "picks", "gems", "tested"}, *collection) {
		return errUsage
	}
	st, cfg, err := openStore()
	if err != nil {
		return err
	}
	ctx = withIndexes(ctx, st, cfg)
	idxs, err := loadIndexes(ctx, st, cfg)
	if err != nil {
		return err
	}
	notes := map[string]map[string]catalogNote{}
	reports := map[string]*healthFile{}
	for _, idx := range idxs {
		switch *collection {
		case "new", "picks":
			notes[idx.Name], err = readNotes(ctx, cfg, idx.Name)
		case "tested":
			reports[idx.Name], err = readHealth(ctx, cfg, idx.Name)
		}
		if err != nil {
			ui.Warn("cannot read %s for %s: %v", *collection, idx.Name, err)
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	query := strings.TrimSpace(strings.Join(fs.Args(), " "))
	// A runtime check is evidence even for a pointer without a local toyfile.
	listFilter := filter
	if *collection == "tested" {
		listFilter.platform = ""
		listFilter.candidates = nil
	}
	results := listFilter.filter(index.Search(idxs, query, 0))
	if query == "" {
		slices.SortStableFunc(results, func(a, b index.Result) int {
			if *collection == "new" {
				return strings.Compare(notes[b.Index][b.Entry.ID].Added, notes[a.Index][a.Entry.ID].Added)
			}
			return cmp.Compare(b.Entry.Stars, a.Entry.Stars)
		})
	}
	hits := []exploreHit{}
	for _, r := range results {
		e := r.Entry
		note := notes[r.Index][e.ID]
		var tested []string
		switch *collection {
		case "new":
			t, err := time.Parse(time.RFC3339, note.Added)
			if err != nil || time.Since(t) > 7*24*time.Hour || time.Since(t) < 0 {
				continue
			}
		case "gems":
			if e.Stars <= 0 || e.Stars >= 5000 {
				continue
			}
		case "picks":
			if !note.Featured {
				continue
			}
		case "tested":
			h := reports[r.Index].forEntry(e)
			if h == nil || h.Stale {
				continue
			}
			for plat, o := range h.Platforms {
				if (o.Status == "tested" || o.Status == "fallback") && (index.Facts{Platforms: []string{plat}}).MatchesPlatform(filter.platform, filter.candidates) {
					tested = append(tested, plat)
				}
			}
			if len(tested) == 0 {
				continue
			}
			slices.Sort(tested)
		}
		from := "author"
		if e.Toyfile != "" {
			from = "index"
		}
		hits = append(hits, exploreHit{
			ID: e.ID, Source: e.Source, Index: r.Index, Desc: e.Desc,
			Commands: r.Facts.Commands, Platforms: r.Facts.Platforms, Tested: tested,
			Categories: r.Facts.Categories, Packaging: from, Stars: e.Stars, catalogNote: note,
		})
		if *limit > 0 && len(hits) >= *limit {
			break
		}
	}
	if *asJSON {
		return writeJSON(map[string]any{"format": jsonFormatVersion, "count": len(hits), "results": hits})
	}
	if len(hits) == 0 {
		ui.Info("No matching packages.")
		return nil
	}
	rows := [][]string{{"COMMAND", "PACKAGE", "CATEGORY", "DESCRIPTION"}}
	if *collection == "tested" {
		rows[0][2] = "TESTED ON"
	}
	choices := make([]ui.Choice, len(hits))
	for i, h := range hits {
		cmd := qryOr(strings.Join(h.Commands, ", "), "—")
		cats := strings.Join(h.Categories, ", ")
		column, builds := cats, qryOr(strings.Join(h.Platforms, ", "), "see upstream")
		if len(h.Tested) > 0 {
			column = strings.Join(h.Tested, ", ")
			builds = "tested on " + column
		}
		rows = append(rows, []string{cmd, h.ID, column, qryTrunc(h.Desc, qryDescWidth)})
		choices[i] = ui.Choice{Title: cmd, ID: h.ID, Description: h.Desc, Commands: h.Commands,
			Details: h.Source + " · packaging from " + h.Packaging + " · " + builds,
			Search:  strings.Join([]string{h.ID, cmd, h.Desc, cats}, " ")}
	}
	if *plain || !interactive() {
		qryTable(rows, 22, 44, 28, 0)
		return nil
	}
	chosen, err := ui.Pick(ctx, choices)
	if err != nil || chosen < 0 {
		return err
	}
	return runInstall(ctx, []string{"--", hits[chosen].ID})
}
