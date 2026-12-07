package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// upstreamServer answers the two calls releaseState makes. rel nil is a 404; runs nil
// makes the runs listing fail.
func upstreamServer(t *testing.T, rel map[string]any, runs []map[string]any) *ghClient {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/repos/o/r/releases/tags/"):
			if rel == nil {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			json.NewEncoder(w).Encode(rel)
		case r.URL.Path == "/repos/o/r/actions/runs":
			if r.URL.Query().Get("branch") != "v1.2.0" {
				t.Errorf("runs asked for branch %q, want the tag", r.URL.Query().Get("branch"))
			}
			if runs == nil {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			json.NewEncoder(w).Encode(map[string]any{"workflow_runs": runs})
		default:
			t.Errorf("unexpected request %s", r.URL)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	return newGitHub(srv.URL, "")
}

func TestReleaseState(t *testing.T) {
	now := time.Date(2026, 11, 24, 12, 0, 0, 0, time.UTC)
	old, young := now.Add(-30*time.Hour).Format(time.RFC3339), now.Add(-2*time.Hour).Format(time.RFC3339)
	ok := map[string]any{"conclusion": "success", "html_url": "https://github.com/o/r/actions/runs/1"}
	failed := map[string]any{"conclusion": "failure", "html_url": "https://github.com/o/r/actions/runs/2"}
	cancelled := map[string]any{"conclusion": "cancelled", "html_url": "https://github.com/o/r/actions/runs/3"}
	for _, c := range []struct {
		name string
		rel  map[string]any
		runs []map[string]any
		want string
	}{
		{"no release for the tag yet", nil, nil, "pending"},
		{"a draft", map[string]any{"draft": true, "published_at": old}, nil, "pending"},
		{"published two hours ago", map[string]any{"published_at": young}, nil, "pending"},
		// dua-cli v3.0.1: its release workflow was cancelled before the macOS files went up.
		{"a run on the tag was cancelled", map[string]any{"published_at": old}, []map[string]any{ok, cancelled}, "incomplete https://github.com/o/r/actions/runs/3"},
		{"a run on the tag failed", map[string]any{"published_at": old}, []map[string]any{failed}, "incomplete https://github.com/o/r/actions/runs/2"},
		// chezmoi 2.74.0: every run finished and a file is gone. That is the entry's to fix.
		{"every run finished", map[string]any{"published_at": old}, []map[string]any{ok}, "renamed"},
		{"no runs at all", map[string]any{"published_at": old}, []map[string]any{}, "renamed"},
		// Hours old with files missing and nothing to blame: the verdict that sends a
		// person to look, not the one that excuses it.
		{"the runs cannot be listed", map[string]any{"published_at": old}, nil, "renamed"},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := releaseState(t.Context(), upstreamServer(t, c.rel, c.runs), "o/r", "v1.2.0", now); got != c.want {
				t.Fatalf("got %q, want %q", got, c.want)
			}
		})
	}
}

func TestUpstreamIssueList(t *testing.T) {
	dir := t.TempDir()
	write := func(body string) string {
		p := filepath.Join(dir, "u.txt")
		os.WriteFile(p, []byte(body), 0o644)
		return p
	}
	got, err := loadUpstreamIssues(write("# why\nOrange-OpenSource/hurl  runtime  https://github.com/Orange-OpenSource/hurl/issues/5426  # libxml2\n"))
	want := upstreamIssue{kind: "runtime", url: "https://github.com/Orange-OpenSource/hurl/issues/5426"}
	if err != nil || got["orange-opensource/hurl"] != want {
		t.Fatalf("got %v, %v", got, err)
	}
	for _, bad := range []string{
		"a/b https://github.com/a/b/issues/1\n",        // no kind
		"a/b broken https://github.com/a/b/issues/1\n", // not a class index-check uses
		"a/b runtime\n", // no URL
		"a/b runtime https://gitlab.com/a/b/-/issues/1\n",     // not github.com
		"a/b runtime https://github.com/a/b/issues/x\n",       // not a number
		"a/b runtime https://github.com/a/../issues/1\n",      // an API path of our choosing
		"a/b runtime https://github.com/a/b/issues/1 extra\n", // a fourth field
		"not-a-repo runtime https://github.com/a/b/issues/1\n",
	} {
		if _, err := loadUpstreamIssues(write(bad)); err == nil {
			t.Errorf("%q should be refused", bad)
		}
	}
}

// The file the scripts read on every run has to parse; a typo there would otherwise show
// up as every known problem turning red at once.
func TestShippedUpstreamIssuesParse(t *testing.T) {
	if _, err := loadUpstreamIssues(filepath.Join("..", "..", "index", "upstream-issues.txt")); err != nil {
		t.Fatal(err)
	}
}

func TestIssueState(t *testing.T) {
	state := "open"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repos/up/tool/issues/7" {
			t.Errorf("asked for %s", r.URL.Path)
		}
		if state == "" {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		json.NewEncoder(w).Encode(map[string]string{"state": state})
	}))
	t.Cleanup(srv.Close)
	gh := newGitHub(srv.URL, "")
	for _, c := range []struct{ state, want string }{{"open", "open"}, {"closed", "closed"}, {"", "unknown"}} {
		state = c.state
		if got := issueState(t.Context(), gh, "https://github.com/up/tool/issues/7"); got != c.want {
			t.Errorf("state %q: got %q, want %q", c.state, got, c.want)
		}
	}
}
