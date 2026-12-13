package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"regexp"
	"slices"
	"time"

	"github.com/Cirraya-LLC/toy/internal/fetch"
	"github.com/Cirraya-LLC/toy/internal/index"
	"github.com/Cirraya-LLC/toy/internal/ref"
	"github.com/Cirraya-LLC/toy/internal/store"
	"github.com/Cirraya-LLC/toy/internal/ui"
)

type observation struct {
	Status       string `json:"status"`
	Tag          string `json:"tag,omitempty"`
	FallbackFrom string `json:"fallback_from,omitempty"`
	Issue        string `json:"issue,omitempty"`
	Runner       string `json:"runner,omitempty"`
}

type healthFile struct {
	Version   int    `json:"version"`
	CheckedAt string `json:"checked_at"`
	RunID     int64  `json:"run_id"`
	Packages  map[string]struct {
		Digest    string                 `json:"digest"`
		Platforms map[string]observation `json:"platforms"`
	} `json:"packages"`
}

type packageHealth struct {
	CheckedAt string                 `json:"checked_at"`
	Stale     bool                   `json:"stale"`
	RunID     int64                  `json:"run_id,omitempty"`
	Platforms map[string]observation `json:"platforms"`
}

var healthLink = regexp.MustCompile(`^https://github\.com/[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+/(issues|actions/runs)/[0-9]+$`)

// Metadata is optional, display-only and scoped to the user's chosen index.
// Never ask the default site about an install by URL or direct host reference.
func readIndexData(ctx context.Context, cfg store.Config, name, file string) ([]byte, error) {
	for _, spec := range cfg.Indexes {
		if spec.Name != name {
			continue
		}
		u, err := url.Parse(spec.URL)
		if err != nil || (u.Scheme != "file" && u.Scheme != "https") || u.User != nil || u.RawQuery != "" {
			break
		}
		// Use only the documented sibling of an index, never a URL from an entry.
		if u.Scheme == "file" && u.Host != "" && u.Host != "localhost" {
			break
		}
		endpoint := u.ResolveReference(&url.URL{Path: file}).String()
		timed, cancel := context.WithTimeout(ctx, 4*time.Second)
		defer cancel()
		return fetch.GetBytes(timed, endpoint, fetch.Options{Name: file})
	}
	return nil, fmt.Errorf("this index does not provide %s", file)
}

func readHealth(ctx context.Context, cfg store.Config, name string) (*healthFile, error) {
	data, err := readIndexData(ctx, cfg, name, "health.json")
	if err != nil {
		return nil, err
	}
	var report healthFile
	if err := json.Unmarshal(data, &report); err != nil || report.Version != 1 {
		return nil, errors.New("invalid health report")
	}
	return &report, nil
}

func (f *healthFile) forEntry(e index.Entry) *packageHealth {
	if f == nil {
		return nil
	}
	p, ok := f.Packages[e.ID]
	want := fmt.Sprintf("%x", sha256.Sum256([]byte(e.ID+"\n"+e.Source+"\n"+e.Toyfile)))
	if !ok || p.Digest != want {
		return nil
	}
	t, err := time.Parse(time.RFC3339, f.CheckedAt)
	if err != nil || time.Until(t) > 5*time.Minute {
		return nil
	}
	h := &packageHealth{CheckedAt: f.CheckedAt, RunID: f.RunID, Stale: time.Since(t) > 72*time.Hour, Platforms: map[string]observation{}}
	for plat, o := range p.Platforms {
		if !platformFilter.MatchString(plat) {
			continue
		}
		switch o.Status {
		case "tested", "download", "known", "failed", "fallback":
		default:
			continue
		}
		if !healthLink.MatchString(o.Issue) {
			o.Issue = ""
		}
		h.Platforms[plat] = o
	}
	if len(h.Platforms) == 0 {
		return nil
	}
	return h
}

func (h *packageHealth) rows(add func(string, string)) {
	if h == nil {
		return
	}
	stamp := h.CheckedAt
	if h.Stale {
		stamp += " (stale)"
	}
	add("last checked", stamp)
	for _, plat := range slices.Sorted(maps.Keys(h.Platforms)) {
		o := h.Platforms[plat]
		detail := map[string]string{"tested": "tested", "known": "known upstream issue", "failed": "check failed", "fallback": "tested fallback", "download": "download only"}[o.Status]
		if o.Tag != "" {
			detail += " · " + o.Tag
		}
		if o.FallbackFrom != "" {
			detail += " (fallback from " + o.FallbackFrom + ")"
		}
		if o.Runner != "" {
			detail += " · " + o.Runner
		}
		if o.Issue != "" {
			detail += " · " + o.Issue
		}
		add(plat, detail)
	}
	if h.RunID > 0 {
		add("check run", fmt.Sprintf("https://github.com/Cirraya-LLC/toy/actions/runs/%d", h.RunID))
	}
}

func runHealth(ctx context.Context, args []string) error {
	fs := qryFlags("health")
	asJSON := fs.Bool("json", false, "write the latest observations as JSON")
	if err := insParseFlags(fs, args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return errUsage
	}
	st, cfg, err := openStore()
	if err != nil {
		return err
	}
	ctx = withIndexes(ctx, st, cfg)
	r, err := cliRef(ctx, st, cfg, fs.Arg(0), false, !*asJSON)
	if err != nil {
		return err
	}
	if r.Kind != ref.KindIndex || r.Version != "" {
		return errors.New("health expects an index ID or short name without a version")
	}
	idxs, err := loadIndexes(ctx, st, cfg)
	if err != nil {
		return err
	}
	e, name, err := findEntry(idxs, r.ID())
	if err != nil {
		return err
	}
	f, err := readHealth(ctx, cfg, name)
	if err != nil {
		return fmt.Errorf("health report unavailable for %s: %w", name, err)
	}
	h := f.forEntry(e)
	if *asJSON {
		return writeJSON(map[string]any{"format": jsonFormatVersion, "id": e.ID, "index": name, "health": h})
	}
	if h == nil {
		ui.Info("%s · unverified (no matching observations)", e.ID)
		return nil
	}
	rows := [][]string{{"package", e.ID}}
	h.rows(func(k, v string) { rows = append(rows, []string{k, v}) })
	qryTable(rows, 32, 0)
	return nil
}
