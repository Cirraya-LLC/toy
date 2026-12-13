package main

import (
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Cirraya-LLC/toy/internal/host"
	"github.com/Cirraya-LLC/toy/internal/index"
	"github.com/Cirraya-LLC/toy/internal/ref"
	"github.com/Cirraya-LLC/toy/internal/sign"
)

func TestProposeNoMinimumStarsButLicenceAndListsApply(t *testing.T) {
	repo := tinyserve
	repo.stars = 0
	unlicensed := tinyserve
	unlicensed.license = ""
	srv := fakeAPI(t, map[string]fakeRepo{"a/b": repo, "a/c": unlicensed})
	cfg := genConfig{prov: newGitHub(srv.URL, ""), host: host.Host{Raw: srv.URL + "/raw/{owner}/{repo}/{ref}/{path}"}}
	idx := &index.Index{}
	r, _ := ref.Parse("a/b")
	e, err := propose(t.Context(), cfg, idx, "submit", r)
	if err != nil || e.Toyfile == "" || e.Stars != 0 || e.Source != "github:a/b" {
		t.Fatal(e, err)
	}
	unlicensedRef, _ := ref.Parse("a/c")
	if _, err := propose(t.Context(), cfg, idx, "submit", unlicensedRef); err == nil {
		t.Fatal("unlicensed")
	}
	if _, err := propose(t.Context(), cfg, idx, "claim", r); err == nil {
		t.Fatal("nothing to claim")
	}
	cfg.lists.delisted = map[string]bool{"a/b": true}
	if _, err := propose(t.Context(), cfg, idx, "submit", r); err == nil {
		t.Fatal("delisted")
	}
	cfg.lists = lists{}
	idx.Upsert(e)
	if _, err := propose(t.Context(), cfg, idx, "submit", r); err == nil {
		t.Fatal("duplicate")
	}
	if _, err := propose(t.Context(), cfg, idx, "claim", r); err == nil {
		t.Fatal("no upstream toy.toml")
	}
}

func TestProposeSignedUpstreamClaim(t *testing.T) {
	r, _ := ref.Parse("alice/tool")
	old := index.Entry{ID: r.ID(), Source: "github:" + r.ID(), Tags: []string{"keep"}}
	key, err := sign.Generate()
	if err != nil {
		t.Fatal(err)
	}
	proof := old
	proof.Key = hex.EncodeToString(key.Public)
	proof.Sig = sign.Sign(key.Private, sign.EntryMessage(proof.ID, proof.Source, []byte(upstreamToml)))
	for _, mode := range []string{"valid", "refresh", "wrong source", "changed file", "no signature", "rotation", "changed source", "inline"} {
		t.Run(mode, func(t *testing.T) {
			current, claim := old, proof
			repo := tinyserve
			repo.toyToml = upstreamToml
			switch mode {
			case "refresh":
				current.Key = proof.Key
			case "wrong source":
				claim.Source = "github:other/tool"
			case "changed file":
				repo.toyToml += "\n"
			case "no signature":
				claim.Sig = ""
			case "rotation":
				current.Key = strings.Repeat("0", 64)
			case "changed source":
				current.Source = "github:other/tool"
			case "inline":
				claim.Toyfile = upstreamToml
			}
			other := fakeHandler(map[string]fakeRepo{r.ID(): repo})
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				if req.URL.Path == "/raw/alice/tool/"+repo.tag+"/toy-claim.json" {
					json.NewEncoder(w).Encode(claim)
					return
				}
				other.ServeHTTP(w, req)
			}))
			defer srv.Close()
			cfg := genConfig{prov: newGitHub(srv.URL, ""), host: host.Host{Raw: srv.URL + "/raw/{owner}/{repo}/{ref}/{path}"}}
			base := &index.Index{Packages: []index.Entry{current}}
			e, err := propose(t.Context(), cfg, base, "claim", r)
			if mode == "valid" || mode == "refresh" {
				if err != nil || e.Key != proof.Key || e.Sig != proof.Sig || e.Toyfile != "" || len(e.Tags) != 1 {
					t.Fatal(e, err)
				}
			} else if err == nil {
				t.Fatal("accepted", mode)
			}
		})
	}
}

func TestProposalReviewNeedsBothRunners(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string) string {
		file := filepath.Join(dir, name)
		if err := os.WriteFile(file, []byte(body), 0644); err != nil {
			t.Fatal(err)
		}
		return file
	}
	a := write("linux", "a/b\tpass\ttool\n")
	b := write("mac", "a/b\tskip\tno build\n")
	c := write("bad", "a/b\tfail\tmissing\n")
	d := write("other", "a/c\tpass\ttool\n")
	e := write("both", "a/b\tfail\tmissing\na/b\tpass\ttool\n")
	f := write("skip", "a/b\tskip\tno build\n")
	for _, pair := range [][]string{{a}, {a, a}, {b, f}, {a, c}, {d, a}, {a, e}} {
		if acceptedResults("a/b", pair) == nil {
			t.Fatal(pair)
		}
	}
	if err := acceptedResults("a/b", []string{a, b}); err != nil {
		t.Fatal(err)
	}
	base := write("base.json", `{"version":1,"packages":[{"id":"z/x","source":"github:z/x"}]}`)
	candidate := write("out.json", `{"version":1,"packages":[{"id":"a/b","source":"github:a/b"}]}`)
	apply := func(id, results string) error {
		return runPropose(t.Context(), []string{"--kind", "submit", "--out", candidate, "--index", base, "--results", results, id})
	}
	if apply("a/c", a+","+b) == nil || apply("a/b", a+","+c) == nil {
		t.Fatal("accepted the wrong candidate")
	}
	if err := apply("a/b", a+","+b); err != nil {
		t.Fatal(err)
	}
	if n := len(loadOut(t, base).Packages); n != 2 {
		t.Fatal(n)
	}
	if apply("a/b", a+","+b) == nil {
		t.Fatal("replaced an existing entry")
	}
}
