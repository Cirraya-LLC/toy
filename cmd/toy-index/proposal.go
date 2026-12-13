package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/Cirraya-LLC/toy/internal/fetch"
	"github.com/Cirraya-LLC/toy/internal/host"
	"github.com/Cirraya-LLC/toy/internal/index"
	"github.com/Cirraya-LLC/toy/internal/ref"
	"github.com/Cirraya-LLC/toy/internal/semver"
	"github.com/Cirraya-LLC/toy/internal/sign"
	"github.com/Cirraya-LLC/toy/internal/toyfile"
	"github.com/Cirraya-LLC/toy/internal/ui"
)

// Community requests use gen's packaging and licence checks without discover's
// popularity threshold. Nobody can set a source URL through an issue form.
func runPropose(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("propose", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	kind := fs.String("kind", "submit", "")
	out := fs.String("out", "", "")
	into := fs.String("index", "index/toy-index.json", "")
	probe := fs.Bool("probe", false, "")
	results := fs.String("results", "", "")
	if err := fs.Parse(args); err != nil || fs.NArg() != 1 || *out == "" || *out == *into {
		return errUsage
	}
	r, err := ref.Parse(fs.Arg(0))
	if err != nil || r.Kind != ref.KindIndex || r.ID() != fs.Arg(0) || r.Version != "" || strings.HasPrefix(r.Owner, "-") {
		return errUsage
	}
	if a, err := os.Stat(*into); err == nil {
		if b, err := os.Stat(*out); err == nil && os.SameFile(a, b) {
			return errors.New("write candidates separately from the live index")
		}
	}
	base, err := strictIndex(*into)
	if err != nil {
		return err
	}
	gh, err := host.Lookup("github", nil)
	if err != nil {
		return err
	}
	ls, err := loadLists("index/licenses.txt", "index/delisted.txt", "index/declined.txt")
	if err != nil {
		return err
	}
	cfg := genConfig{host: gh, lists: ls, probe: *probe, prov: newGitHub("", os.Getenv("GITHUB_TOKEN"))}
	if *results != "" {
		candidate, err := strictIndex(*out)
		if err != nil {
			return err
		}
		if len(candidate.Packages) != 1 || candidate.Packages[0].ID != r.ID() {
			return errors.New("expected exactly one candidate matching the reviewed repository")
		}
		entry := candidate.Packages[0]
		if err := validateProposal(base, ls, *kind, entry); err != nil {
			return err
		}
		if err := acceptedResults(entry.ID, strings.Split(*results, ",")); err != nil {
			return err
		}
		if *kind == "claim" {
			// Verify the published proof again on the trusted runner. The branch
			// can only contain the key that is still present on the upstream tag.
			tag, err := latestStable(ctx, gh, r)
			if err != nil {
				return err
			}
			confirmed, err := claimAt(ctx, gh, r, tag)
			if err != nil {
				return err
			}
			if entry.Key != confirmed.Key || entry.Sig != confirmed.Sig {
				return errors.New("claim changed since the tests ran")
			}
		}
		base.Upsert(entry)
		return writeIndex(*into, base)
	}
	entry, err := propose(ctx, cfg, base, *kind, r)
	if err != nil {
		return err
	}
	ui.Info("%s: %s, %d stars, %s packaging", *kind, r.ID(), entry.Stars, map[bool]string{true: "index", false: "upstream"}[entry.Toyfile != ""])
	return writeIndex(*out, &index.Index{Version: index.Version, Packages: []index.Entry{entry}})
}

func strictIndex(path string) (*index.Index, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	idx, skipped, err := index.Load(data, path)
	if err != nil {
		return nil, err
	}
	if skipped != 0 {
		return nil, fmt.Errorf("%s contains %d invalid entries", path, skipped)
	}
	return idx, nil
}

func propose(ctx context.Context, cfg genConfig, base *index.Index, kind string, r ref.Ref) (index.Entry, error) {
	var empty index.Entry
	if kind != "submit" && kind != "claim" {
		return empty, errUsage
	}
	old, exists := base.Find(r.ID())
	if kind == "submit" && exists {
		return empty, errors.New("already indexed; use the claim form for signed upstream packaging")
	}
	if kind == "claim" && !exists {
		return empty, errors.New("submit the project before claiming it")
	}
	res := genOne(ctx, cfg, &index.Index{}, r.ID())
	if res.err != nil {
		return empty, res.err
	}
	if res.skip != "" {
		return empty, errors.New(res.skip)
	}
	entry := res.entry
	if kind == "claim" {
		if !res.pointer {
			return empty, errors.New("claim requires toy.toml at the upstream release tag")
		}
		if cfg.host.Clone != "" {
			tag, err := latestStable(ctx, cfg.host, r)
			if err != nil {
				return empty, err
			}
			if tag != res.tag {
				return empty, fmt.Errorf("the latest release %s and the client's stable tag %s differ", res.tag, tag)
			}
		}
		proof, err := claimAt(ctx, cfg.host, r, res.tag)
		if err != nil {
			return empty, err
		}
		entry.Key, entry.Sig = proof.Key, proof.Sig
		entry.Tags, entry.Installs = old.Tags, old.Installs
	}
	if err := validateProposal(base, cfg.lists, kind, entry); err != nil {
		return empty, err
	}
	return entry, nil
}

func validateProposal(base *index.Index, ls lists, kind string, e index.Entry) error {
	if ls.delisted[foldRepo(e.ID)] || ls.declined[foldRepo(e.ID)] {
		return errors.New("this repository has been removed or declined")
	}
	if e.Source != "github:"+e.ID {
		return errors.New("the source must match the submitted GitHub repository")
	}
	existing, found := base.Find(e.ID)
	switch kind {
	case "submit":
		if found || e.Key != "" || e.Sig != "" {
			return errors.New("submissions cannot replace an existing listing or assert a signing key")
		}
	case "claim":
		if !found || existing.ID != e.ID || existing.Source != e.Source {
			return errors.New("the claim must exactly match the existing ID and source")
		}
		if e.Toyfile != "" || e.Key == "" || e.Sig == "" {
			return errors.New("a claim needs a signed upstream toy.toml")
		}
		if existing.Key != "" && !strings.EqualFold(existing.Key, e.Key) {
			return errors.New("key rotation requires separate maintainer review")
		}
	default:
		return errUsage
	}
	return nil
}

func latestStable(ctx context.Context, h host.Host, r ref.Ref) (string, error) {
	tags, err := host.Tags(ctx, h.CloneURL(r.Owner, r.Repo))
	if err != nil {
		return "", err
	}
	v, err := semver.Max(tags, false, r.Repo)
	if err != nil {
		return "", err
	}
	return v.Raw, nil
}

func claimAt(ctx context.Context, h host.Host, r ref.Ref, tag string) (index.Entry, error) {
	var proof index.Entry
	get := func(file string) ([]byte, error) {
		return fetch.GetBytes(ctx, h.RawURL(r.Owner, r.Repo, tag, file), fetch.Options{Name: file})
	}
	data, err := get("toy-claim.json")
	if err != nil {
		return proof, fmt.Errorf("cannot read upstream toy-claim.json: %w", err)
	}
	if err := json.Unmarshal(data, &proof); err != nil {
		return proof, fmt.Errorf("invalid toy-claim.json: %w", err)
	}
	if proof.ID != r.ID() || proof.Source != "github:"+r.ID() || proof.Toyfile != "" {
		return proof, errors.New("expected a pointer for this repository from toy publish without --inline")
	}
	raw, err := get("toy.toml")
	if err != nil {
		return proof, err
	}
	if _, err = toyfile.Parse(raw); err != nil {
		return proof, err
	}
	if err := sign.Verify(proof.Key, sign.EntryMessage(proof.ID, proof.Source, raw), proof.Sig); err != nil {
		return proof, fmt.Errorf("upstream signature at %s: %w", tag, err)
	}
	return proof, nil
}

// Expect one result per isolated runner. A platform without a build may
// skip, but the entry must pass on at least one runner and fail on neither.
func acceptedResults(id string, paths []string) error {
	if len(paths) != 2 || paths[0] == paths[1] {
		return errors.New("expected separate Linux and macOS results")
	}
	passed := false
	for _, path := range paths {
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		row := strings.TrimSuffix(string(data), "\n")
		fields := strings.Split(row, "\t")
		if strings.ContainsAny(row, "\r\n") || len(fields) != 3 || fields[0] != id {
			return fmt.Errorf("unexpected results in %s", path)
		}
		switch fields[1] {
		case "pass":
			passed = true
		case "skip":
		default:
			return fmt.Errorf("check did not pass in %s", path)
		}
	}
	if !passed {
		return errors.New("neither platform could install this tool")
	}
	return nil
}
