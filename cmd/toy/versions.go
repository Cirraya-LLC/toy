package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/Cirraya-LLC/toy/internal/host"
	"github.com/Cirraya-LLC/toy/internal/index"
	"github.com/Cirraya-LLC/toy/internal/platform"
	"github.com/Cirraya-LLC/toy/internal/ref"
	"github.com/Cirraya-LLC/toy/internal/semver"
	"github.com/Cirraya-LLC/toy/internal/store"
	"github.com/Cirraya-LLC/toy/internal/toyfile"
	"github.com/Cirraya-LLC/toy/internal/ui"
)

func writeJSON(v any) error {
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

func runVersions(ctx context.Context, args []string) error {
	fs := qryFlags("versions")
	asJSON := fs.Bool("json", false, "write version tags as JSON")
	pre := fs.Bool("pre", false, "include pre-releases")
	limit := fs.Int("limit", 20, "maximum tags to show (0 for all)")
	if err := insParseFlags(fs, args); err != nil {
		return err
	}
	if fs.NArg() != 1 || *limit < 0 {
		return errUsage
	}
	st, cfg, err := openStore()
	if err != nil {
		return err
	}
	ctx = withIndexes(ctx, st, cfg)
	r, err := cliRef(ctx, st, cfg, fs.Arg(0), true, !*asJSON)
	if err != nil {
		return err
	}
	if r.Version != "" {
		return errors.New("versions expects a package name without @version")
	}
	if r.Kind == ref.KindIndex {
		idxs, err := loadIndexes(ctx, st, cfg)
		if err != nil {
			return err
		}
		e, _, err := findEntry(idxs, r.ID())
		if err != nil {
			return err
		}
		r, err = ref.Parse(e.Source)
		if err != nil {
			return err
		}
	}
	if r.Kind != ref.KindHost {
		return errors.New("fixed URLs have no version tags")
	}
	h, err := host.Lookup(r.Host, cfg.Hosts)
	if err != nil {
		return err
	}
	timed, cancel := context.WithTimeout(ctx, rsvTagsTimeout)
	defer cancel()
	tags, err := host.Tags(timed, h.CloneURL(r.Owner, r.Repo))
	if err != nil {
		return err
	}
	vs, err := semver.Versions(tags, *pre, r.Repo)
	if err != nil {
		return err
	}
	slices.SortStableFunc(vs, func(a, b semver.V) int { return semver.Compare(b, a) })
	total := len(vs)
	if *limit > 0 {
		vs = vs[:min(*limit, total)]
	}
	names := make([]string, len(vs))
	for i, v := range vs {
		names[i] = v.Raw
	}
	r.Version = ""
	installed, _ := st.LoadManifest(r.String())
	if *asJSON {
		return writeJSON(map[string]any{"format": jsonFormatVersion, "source": r.String(), "installed": installed.Tag, "pinned": installed.Pinned, "total": total, "tags": names})
	}
	ui.Info("%s · %d of %d version tags (release files may still be missing)", r.String(), len(names), total)
	for _, v := range names {
		note := ""
		if installed.Tag == v {
			note = "  (installed)"
			if installed.Pinned {
				note = "  (installed, pinned)"
			}
		}
		ui.Info("  %s%s", v, note)
	}
	return nil
}

func runPin(ctx context.Context, args []string) error   { return changePin(ctx, args, true) }
func runUnpin(ctx context.Context, args []string) error { return changePin(ctx, args, false) }

func changePin(ctx context.Context, args []string, hold bool) error {
	if len(args) != 1 || strings.HasPrefix(args[0], "-") {
		return errUsage
	}
	st, _, err := openStore()
	if err != nil {
		return err
	}
	m, err := st.FindByName(args[0])
	if err != nil {
		return err
	}
	if hold && m.Tag == "" {
		return errors.New("a fixed URL has no version to pin")
	}
	return st.WithPackageLock(m.ID, func() error {
		return st.WithActivationLock(func() error {
			if err := ctx.Err(); err != nil {
				return err
			}
			fresh, err := st.LoadManifest(m.ID)
			if err != nil {
				return err
			}
			if fresh.Tag != m.Tag {
				return errors.New("the installed version changed during the operation; retry")
			}
			fresh.Pinned = hold
			if err := st.SaveManifest(fresh); err != nil {
				return err
			}
			action := "unpinned"
			if hold {
				action = "pinned"
			}
			ui.Info("%s %s at %s", action, fresh.Name, fresh.Tag)
			return nil
		})
	})
}

func saveRelease(m *store.Manifest, old *store.Manifest, res *resolved, items []insItem) {
	m.Pinned = res.Hold
	if m.Tag == "" {
		return
	}
	current := &store.Release{
		Platform: platform.Candidates()[0], Tag: m.Tag, Toyfile: string(res.Raw), Inline: res.Toyfile.Origin == toyfile.OriginIndex,
		Index: res.IndexName, IndexID: m.IndexID, Hashes: map[string]string{},
	}
	if res.Entry != nil && res.Signer != "" {
		current.Key = res.Entry.Key
		current.Signature = res.Entry.Sig
	}
	for _, it := range items {
		current.Hashes[it.name] = it.sum
	}
	m.Current = current
	if old == nil || old.ID != m.ID {
		return
	}
	m.Pinned = m.Pinned || old.Pinned
	switch {
	case old.Tag == m.Tag:
		m.Previous = old.Previous
	case old.Current != nil:
		m.Previous = old.Current
	case old.Tag != "": // A pre-0.5 manifest: re-resolve the old tag when needed.
		m.Previous = &store.Release{Tag: old.Tag, IndexID: old.IndexID, LegacySHA256: old.SHA256}
	}
}

func runRollback(ctx context.Context, args []string) error {
	if len(args) != 1 || strings.HasPrefix(args[0], "-") {
		return errUsage
	}
	st, cfg, err := openStore()
	if err != nil {
		return err
	}
	m, err := st.FindByName(args[0])
	if err != nil {
		return err
	}
	if m.Pinned {
		return pinnedError(m)
	}
	prev := m.Previous
	if prev == nil || prev.Tag == "" {
		return fmt.Errorf("%s has no previous installed release", m.Name)
	}
	res, err := restoreRelease(ctx, st, cfg, m, *prev)
	if err != nil {
		return fmt.Errorf("cannot restore %s at %s: %w", m.Name, prev.Tag, err)
	}
	ui.Step("rolling back %s from %s to %s", m.Name, m.Tag, prev.Tag)
	return insPerform(ctx, st, cfg, res, &m, false)
}

func pinnedError(m store.Manifest) error {
	return fmt.Errorf("%s is pinned at %s; run toy unpin %s before changing versions", m.Name, m.Tag, m.Name)
}

func restoreRelease(ctx context.Context, st *store.Store, cfg store.Config, m store.Manifest, p store.Release) (*resolved, error) {
	r, err := ref.Parse(m.ID + "@" + p.Tag)
	if err != nil || r.Kind != ref.KindHost || r.Version != p.Tag {
		return nil, errors.New("invalid saved tag or source")
	}
	if p.Toyfile == "" {
		if p.IndexID != "" {
			r, err = ref.Parse(p.IndexID + "@" + p.Tag)
			if err != nil || r.Kind != ref.KindIndex {
				return nil, errors.New("invalid saved index ID")
			}
		}
		res, err := resolve(ctx, st, cfg, r)
		if err != nil {
			return nil, err
		}
		if insPackageID(res) != m.ID || res.Tag != p.Tag {
			return nil, errors.New("the saved version now resolves to a different release")
		}
		items, err := insItems(res)
		if err != nil {
			return nil, err
		}
		if len(items) != 1 || p.LegacySHA256 == "" {
			return nil, errors.New("the old manifest has no complete set of checksums; install the exact tag explicitly")
		}
		res.ExpectedHashes = map[string]string{items[0].name: p.LegacySHA256}
		return res, nil
	}
	h, err := host.Lookup(r.Host, cfg.Hosts)
	if err != nil {
		return nil, err
	}
	raw := []byte(p.Toyfile)
	origin, trust := toyfile.OriginUpstream, store.TrustHost
	if p.Inline {
		origin, trust = toyfile.OriginIndex, store.TrustIndexed
	}
	tf, err := toyfile.ParseFrom(raw, origin)
	if err != nil {
		return nil, err
	}
	if len(p.Hashes) == 0 {
		return nil, errors.New("the saved release has no checksums")
	}
	r.Version = ""
	res := &resolved{Ref: r, HostName: r.Host, Host: h, Owner: r.Owner, Repo: r.Repo,
		Tag: p.Tag, Version: rsvPinned(p.Tag, r.Repo), Toyfile: tf, Raw: raw, Trust: trust,
		IndexName: p.Index, ExpectedHashes: p.Hashes,
	}
	if p.IndexID != "" {
		e := index.Entry{ID: p.IndexID, Source: m.ID, Key: p.Key, Sig: p.Signature}
		res.Entry = &e
		rsvApplySignature(p.Index, e, res)
		if p.Key != "" && res.Signer == "" {
			return nil, errors.New("the saved signature no longer verifies")
		}
	}
	return res, nil
}
