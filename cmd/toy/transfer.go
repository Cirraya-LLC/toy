package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/Cirraya-LLC/toy/internal/platform"
	"github.com/Cirraya-LLC/toy/internal/ref"
	"github.com/Cirraya-LLC/toy/internal/store"
	"github.com/Cirraya-LLC/toy/internal/ui"
)

// A portable list expresses constraints, never instructions. In particular it
// cannot add a host, a mirror, a download URL or a line of inline packaging.
// Resolution uses the receiving machine's own configuration.
type bundle struct {
	Format   int           `json:"format"`
	Packages []bundleEntry `json:"packages"`
}

type bundleEntry struct {
	Ref      string            `json:"ref"`    // original index ID, or the explicit host reference
	Source   string            `json:"source"` // resolved host:owner/repo, even on an index route
	Tag      string            `json:"tag"`
	Pinned   bool              `json:"pinned"`
	Trust    string            `json:"trust"`
	Key      string            `json:"key,omitempty"` // public verification key only
	Platform string            `json:"platform"`
	Recipe   string            `json:"toyfile_sha256,omitempty"`
	Hashes   map[string]string `json:"hashes,omitempty"`
	Legacy   string            `json:"legacy_sha256,omitempty"` // old manifests only recorded the first asset
}

const maxBundleSize = 8 << 20

func runExport(ctx context.Context, args []string) error {
	fs := qryFlags("export")
	output := fs.String("output", "-", "write a new file (default stdout)")
	skipURLs := fs.Bool("skip-urls", false, "explicitly omit installs from fixed URLs and local files")
	if err := insParseFlags(fs, args); err != nil {
		return err
	}
	if fs.NArg() != 0 || *output == "" {
		return errUsage
	}
	st, _, err := openStore()
	if err != nil {
		return err
	}
	ms, err := st.ListManifests()
	if err != nil {
		return err
	}
	b := bundle{Format: 1, Packages: []bundleEntry{}}
	for _, m := range ms {
		if err := ctx.Err(); err != nil {
			return err
		}
		if m.Tag == "" || strings.Contains(m.ID, "://") {
			if !*skipURLs {
				return errors.New("fixed URLs and local files are not portable; use --skip-urls to exclude them explicitly")
			}
			ui.Warn("omitting fixed URL install %s", m.Name)
			continue
		}
		item := bundleEntry{Ref: manifestRef(m), Source: m.ID, Tag: m.Tag, Pinned: m.Pinned, Trust: m.Trust, Platform: platform.Candidates()[0]}
		if cur := m.Current; cur != nil {
			if cur.Tag != m.Tag || cur.Toyfile == "" || len(cur.Hashes) == 0 {
				return fmt.Errorf("%s has an incomplete install record; reinstall the exact version before exporting", m.Name)
			}
			item.Hashes = cur.Hashes
			item.Key = cur.Key
			if cur.Platform != "" {
				item.Platform = cur.Platform
			}
			item.Recipe = fmt.Sprintf("%x", sha256.Sum256([]byte(cur.Toyfile)))
		} else {
			if m.Signer != "" || m.Trust == store.TrustSigned {
				return fmt.Errorf("%s needs a full signing key in its install record; reinstall the signed version before exporting", m.Name)
			}
			item.Legacy = m.SHA256
		}
		b.Packages = append(b.Packages, item)
	}
	if err := b.validate(); err != nil {
		return err
	}
	data, err := json.MarshalIndent(b, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	if len(data) > maxBundleSize {
		return errors.New("package list exceeds 8 MiB")
	}
	if *output == "-" {
		_, err = os.Stdout.Write(data)
		return err
	}
	file, err := os.OpenFile(*output, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	_, err = file.Write(data)
	if cerr := file.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = os.Remove(*output)
		return err
	}
	ui.Info("Exported %d packages to %s", len(b.Packages), *output)
	return nil
}

func validDigest(s string) bool {
	if len(s) != sha256.Size*2 {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}

func (p bundleEntry) validate() error {
	route, err := ref.Parse(p.Ref)
	if err != nil || route.Kind == ref.KindURL || route.Version != "" || route.String() != p.Ref {
		return errors.New("expected a full index ID or host reference")
	}
	src, err := ref.Parse(p.Source)
	if err != nil || src.Kind != ref.KindHost || src.Version != "" || src.String() != p.Source || (route.Kind == ref.KindHost && p.Ref != p.Source) {
		return errors.New("invalid or inconsistent host source")
	}
	versioned, err := ref.Parse(p.Source + "@" + p.Tag)
	if err != nil || versioned.Version != p.Tag || p.Tag == "" {
		return errors.New("invalid release tag")
	}
	if !platformFilter.MatchString(p.Platform) || !strings.Contains(p.Platform, "/") {
		return errors.New("invalid platform")
	}
	switch p.Trust {
	case store.TrustHost:
	case store.TrustSigned, store.TrustIndexed:
		if route.Kind != ref.KindIndex {
			return errors.New("this trust level requires an index reference")
		}
	default:
		return errors.New("unknown trust level")
	}
	if p.Key != "" && (!validDigest(p.Key) || route.Kind != ref.KindIndex) || p.Trust == store.TrustSigned && p.Key == "" {
		return errors.New("missing or invalid public key")
	}
	if p.Legacy != "" {
		if !validDigest(p.Legacy) || len(p.Hashes) != 0 || p.Recipe != "" || p.Key != "" {
			return errors.New("invalid legacy checksum")
		}
		return nil
	}
	if len(p.Hashes) == 0 || !validDigest(p.Recipe) {
		return errors.New("missing checksum or packaging digest")
	}
	for name, sum := range p.Hashes {
		if name == "" || strings.ContainsAny(name, "/\\\r\n\x00") || !validDigest(sum) {
			return errors.New("invalid asset name or checksum")
		}
	}
	return nil
}

func (b bundle) validate() error {
	if b.Format != 1 || b.Packages == nil {
		return errors.New("expected a toy export with format 1 and a packages array")
	}
	seenRef, seenSource := map[string]bool{}, map[string]bool{}
	for i, p := range b.Packages {
		if err := p.validate(); err != nil {
			return fmt.Errorf("package %d: %w", i+1, err)
		}
		id, source := strings.ToLower(p.Ref), strings.ToLower(p.Source)
		if seenRef[id] || seenSource[source] {
			return fmt.Errorf("package %d duplicates a reference or source", i+1)
		}
		seenRef[id], seenSource[source] = true, true
	}
	return nil
}

func decodeBundle(in io.Reader) (bundle, error) {
	var b bundle
	data, err := io.ReadAll(io.LimitReader(in, maxBundleSize+1))
	if err != nil {
		return b, err
	}
	if len(data) > maxBundleSize {
		return b, errors.New("package list exceeds 8 MiB")
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&b); err != nil {
		return b, fmt.Errorf("cannot read toy export: %w", err)
	}
	if err := dec.Decode(new(any)); err != io.EOF {
		return b, errors.New("unexpected data after package list")
	}
	return b, b.validate()
}

type importResult struct {
	Ref           string `json:"ref"`
	Tag           string `json:"tag"`
	Status        string `json:"status"`
	Pinned        bool   `json:"pinned"`
	CrossPlatform bool   `json:"cross_platform,omitempty"`
	Error         string `json:"error,omitempty"`
}

func runImport(ctx context.Context, args []string) error {
	fs := qryFlags("import")
	jobs := fs.Int("jobs", defaultJobs, "concurrent installs (1-16)")
	dry := fs.Bool("dry-run", false, "verify resolution and packaging without installing")
	asJSON := fs.Bool("json", false, "print import results as JSON")
	if err := insParseFlags(fs, args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return errUsage
	}
	in := os.Stdin
	if fs.Arg(0) != "-" {
		f, err := os.Open(fs.Arg(0))
		if err != nil {
			return err
		}
		defer f.Close()
		in = f
	}
	b, err := decodeBundle(in)
	if err != nil {
		return err
	}
	st, cfg, err := openStore()
	if err != nil {
		return err
	}
	ctx = withIndexes(ctx, st, cfg)
	current := platform.Candidates()[0]
	plans, err := planInstalls(ctx, len(b.Packages), *jobs, func(ctx context.Context, i int) (ref.Ref, *resolved, error) {
		item := b.Packages[i]
		r, err := ref.Parse(item.Ref + "@" + item.Tag)
		if err != nil {
			return r, nil, err
		}
		res, err := item.resolve(ctx, st, cfg, r, current)
		return r, res, err
	})
	if err != nil {
		return err
	}
	rows, err := parallel(ctx, len(plans), *jobs, func(ctx context.Context, i int) importResult {
		item, p := b.Packages[i], plans[i]
		row := importResult{Ref: item.Ref, Tag: item.Tag, Pinned: item.Pinned, CrossPlatform: item.Platform != current}
		problem := p.err
		if problem == nil {
			var old *store.Manifest
			old, problem = insExisting(st, p.res)
			if problem == nil {
				if old != nil && old.Pinned {
					row.Pinned = true
				}
				problem = applyImport(ctx, st, cfg, p.res, old, *dry)
			}
		}
		switch {
		case problem != nil:
			row.Status = "failed"
			row.Error = ui.SafeText(problem.Error())
		case *dry:
			row.Status = "would_install"
		default:
			row.Status = "installed"
		}
		return row
	})
	if err != nil {
		return err
	}
	failures := 0
	for _, row := range rows {
		if row.Status == "failed" {
			failures++
			if !*asJSON {
				ui.Error("%s: %s", row.Ref, row.Error)
			}
		} else if *dry && !*asJSON {
			ui.Info("%s@%s  (pinned: %t)", row.Ref, row.Tag, row.Pinned)
		}
	}
	if *asJSON {
		if err := writeJSON(map[string]any{"format": jsonFormatVersion, "dry_run": *dry, "results": rows, "failed": failures}); err != nil {
			return err
		}
	} else if *dry {
		ui.Info("Preview only. Artifacts and command links will be verified at install time.")
	}
	if failures != 0 {
		return fmt.Errorf("%d package(s) could not be imported", failures)
	}
	return nil
}

func (p bundleEntry) resolve(ctx context.Context, st *store.Store, cfg store.Config, r ref.Ref, current string) (*resolved, error) {
	// Check an index pointer before following it, even in preview mode.
	if r.Kind == ref.KindIndex {
		idxs, err := loadIndexes(ctx, st, cfg)
		if err != nil {
			return nil, err
		}
		entry, _, err := findEntry(idxs, r.ID())
		if err != nil {
			return nil, err
		}
		if entry.ID != p.Ref || entry.Source != p.Source {
			return nil, errors.New("index source differs from the export")
		}
	}
	res, err := resolve(ctx, st, cfg, r)
	if err != nil {
		return nil, err
	}
	if insPackageID(res) != p.Source || res.Tag != p.Tag {
		return nil, errors.New("the export resolves to a different source or tag")
	}
	if store.TrustRank(res.Trust) < store.TrustRank(p.Trust) {
		return nil, errors.New("trust would drop below the exported level")
	}
	if p.Key != "" && (res.Entry == nil || res.Signer == "" || !strings.EqualFold(res.Entry.Key, p.Key)) {
		return nil, errors.New("the public key differs from the export")
	}
	if p.Recipe != "" && !strings.EqualFold(p.Recipe, fmt.Sprintf("%x", sha256.Sum256(res.Raw))) {
		return nil, errors.New("toy.toml changed since export; review the packaging before installing separately")
	}
	items, err := insItems(res)
	if err != nil {
		return nil, err
	}
	switch {
	case p.Legacy != "" && len(items) != 1:
		return nil, errors.New("the old manifest did not record all checksums; reinstall before exporting")
	case p.Legacy != "":
		if p.Platform == current || res.Toyfile.IsScript() {
			res.ExpectedHashes = map[string]string{items[0].name: p.Legacy}
		}
	case p.Platform == current || res.Toyfile.IsScript():
		res.ExpectedHashes = p.Hashes
	default:
		// The same asset can serve several architectures. Keep its exported
		// checksum even if this machine has a different platform key.
		if sum := p.Hashes[items[0].name]; sum != "" {
			res.ExpectedHashes = map[string]string{items[0].name: sum}
		}
	}
	if err := applyHashes(items, res.ExpectedHashes); err != nil {
		return nil, err
	}
	if res.ExpectedHashes == nil {
		ui.Warn("%s: %s → %s, verifying a different build using the destination's normal checksum and first-use rules", p.Ref, p.Platform, current)
	}
	res.Hold = p.Pinned
	return res, nil
}

func applyImport(ctx context.Context, st *store.Store, cfg store.Config, res *resolved, old *store.Manifest, dry bool) error {
	if insSourceChanged(old, res) || insTrustDowngraded(old, res) {
		return errors.New("import would change an installed source or reduce trust")
	}
	if old != nil && old.Pinned && old.Tag != res.Tag {
		return pinnedError(*old)
	}
	if old != nil && insIsOlder(*old, res) {
		ui.Warn("%s: restoring an older release (%s → %s)", old.Name, old.Tag, res.Tag)
	}
	if dry {
		return nil
	}
	// An import always asks for the exact tag. Recreate missing command links
	// and persist new holds in the same activation as the verified install.
	return insPerform(ctx, st, cfg, res, old, false)
}
