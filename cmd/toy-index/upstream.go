package main

// upstream: what the regression scripts ask GitHub when a failure may not be the entry's.
//
// index-check and index-urls both read their verdicts as "fix the entry" unless told
// otherwise, which is right for the failures they were built for -- a renamed asset, a
// wrong path in [bin]. In November 2026 most of what they reported was neither:
//
//   - a release that went out half built. dua-cli v3.0.1, ouroboros v0.60.0 and
//     coreutils 0.13.0 all had a release workflow that was cancelled or failed part way,
//     so some platforms' files never arrived. toy installs the release before it, with a
//     warning, and the entry is right; "regenerate this entry" was the wrong advice
//   - a binary that stopped running on a newer system: hurl's Linux build links
//     libxml2.so.2, which Ubuntu 26.04 no longer has. Upstream has an issue open for it,
//     and until they ship, nothing in the entry can help
//
// Both kept the daily check red for weeks, and a check that is always red stops being
// read -- the next real failure lands on an issue nobody opens. So:
//
//   toy-index upstream release owner/repo tag
//       pending                the release is a draft, missing, or under six hours old
//       incomplete <run-url>   a workflow run on that tag failed or was cancelled
//       renamed                published hours ago, every run on it finished: the files
//                              the entry names are really gone
//
//   toy-index upstream issue owner/repo
//       open|closed|unknown <kind> <url>   the entry has a line in index/upstream-issues.txt
//       (nothing)                          it does not
//
// <kind> is the one class of failure (entry, runtime, network) the issue explains. A
// line excuses that class only: hurl's runtime failure is upstream's, but if hurl also
// renamed its assets one day, that would be an entry failure and must still be seen.
//
// "unknown" (GitHub could not be asked) is read as open by the scripts: a rate limit must
// not turn a known problem into a red day.

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// releaseGrace is how long a release may lack files before it counts as finished: tags
// often go up well before the files do (rclone took over an hour, §14.25).
const releaseGrace = 6 * time.Hour

func runUpstream(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return errUsage
	}
	fs := flag.NewFlagSet("upstream", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	list := fs.String("list", filepath.Join("index", "upstream-issues.txt"), "")
	token := fs.String("token", "", "")
	if err := fs.Parse(args[1:]); err != nil {
		return errUsage
	}
	tok := *token
	if tok == "" {
		tok = os.Getenv("GITHUB_TOKEN")
	}
	gh := newGitHub("", tok)
	switch {
	case args[0] == "release" && fs.NArg() == 2:
		repo, err := listID(fs.Arg(0))
		if err != nil {
			return err
		}
		fmt.Println(releaseState(ctx, gh, repo, fs.Arg(1), time.Now()))
		return nil
	case args[0] == "issue" && fs.NArg() == 1:
		issues, err := loadUpstreamIssues(*list)
		if err != nil {
			return err
		}
		known, ok := issues[foldRepo(fs.Arg(0))]
		if !ok {
			return nil
		}
		fmt.Println(issueState(ctx, gh, known.url), known.kind, known.url)
		return nil
	}
	return errUsage
}

// releaseState never fails: anything GitHub cannot answer reads as pending, which is
// what the scripts did before they could ask more than the release date.
func releaseState(ctx context.Context, gh *ghClient, repo, tag string, now time.Time) string {
	var rel struct {
		Draft     bool       `json:"draft"`
		Published *time.Time `json:"published_at"`
	}
	if err := gh.get(ctx, "/repos/"+repo+"/releases/tags/"+url.PathEscape(tag), &rel); err != nil {
		if !errors.Is(err, errNoRepo) {
			fmt.Fprintf(os.Stderr, "upstream: %v\n", err)
		}
		return "pending"
	}
	if rel.Draft || rel.Published == nil || now.Sub(*rel.Published) < releaseGrace {
		return "pending"
	}
	// A push of a tag and a release published from it both name the tag as the run's
	// branch, which is how GitHub lists them.
	var runs struct {
		Runs []struct {
			Conclusion string `json:"conclusion"`
			URL        string `json:"html_url"`
		} `json:"workflow_runs"`
	}
	if err := gh.get(ctx, "/repos/"+repo+"/actions/runs?per_page=50&branch="+url.QueryEscape(tag), &runs); err != nil {
		fmt.Fprintf(os.Stderr, "upstream: %v\n", err)
		return "renamed" // the release is hours old and has no files; that is the safe verdict
	}
	for _, r := range runs.Runs {
		switch r.Conclusion {
		case "failure", "cancelled", "timed_out", "startup_failure":
			return "incomplete " + r.URL
		}
	}
	return "renamed"
}

func issueState(ctx context.Context, gh *ghClient, issue string) string {
	m := upstreamIssueURL.FindStringSubmatch(issue)
	var res struct {
		State string `json:"state"`
	}
	if err := gh.get(ctx, "/repos/"+m[1]+"/"+m[2]+"/issues/"+m[3], &res); err != nil {
		fmt.Fprintf(os.Stderr, "upstream: %v\n", err)
		return "unknown"
	}
	switch res.State {
	case "open", "closed":
		return res.State
	}
	return "unknown"
}

// upstreamIssueURL is an issue or pull request on github.com. Its parts go into an API
// path, so they are held to the characters an owner and a repository may use.
var upstreamIssueURL = regexp.MustCompile(`^https://github\.com/([A-Za-z0-9-]+)/([A-Za-z0-9._-]+)/(?:issues|pull)/([0-9]+)$`)

type upstreamIssue struct{ kind, url string }

// loadUpstreamIssues reads index/upstream-issues.txt: owner/repo, the class of failure
// it explains, and the upstream issue. Like the other lists, # starts a comment.
func loadUpstreamIssues(path string) (map[string]upstreamIssue, error) {
	out := map[string]upstreamIssue{}
	err := eachListLine(path, func(n int, f []string) error {
		if len(f) != 3 {
			return fmt.Errorf("%s:%d: want owner/repo, entry|runtime|network, and the upstream issue's URL", path, n)
		}
		id, err := listID(f[0])
		if err != nil {
			return fmt.Errorf("%s:%d: %w", path, n, err)
		}
		switch f[1] {
		case "entry", "runtime", "network":
		default:
			return fmt.Errorf("%s:%d: %q is not one of entry, runtime, network (index-check's classes)", path, n, f[1])
		}
		if !upstreamIssueURL.MatchString(f[2]) || strings.Contains(f[2], "/../") || strings.Contains(f[2], "/./") {
			return fmt.Errorf("%s:%d: %q is not a github.com issue or pull request URL", path, n, f[2])
		}
		out[foldRepo(id)] = upstreamIssue{kind: f[1], url: f[2]}
		return nil
	})
	return out, err
}
