package main

import (
	"encoding/json"
	"net/url"
	"strings"
	"testing"
)

func TestCommunityForms(t *testing.T) {
	for _, c := range []struct{ action, kind, template string }{
		{"submit", "", "submit.yml"}, {"claim", "", "claim.yml"}, {"feedback", "recommend", "feedback.yml"},
		{"feedback", "problem", "stale-entry.yml"}, {"feedback", "delist", "delist.yml"}, {"report", "", ""},
	} {
		args := []string{"--json"}
		if c.kind != "" {
			args = append(args, "--kind", c.kind)
		}
		args = append(args, "github:alice/tool")
		out := sgnCaptureStdout(t, func() {
			if err := community(c.action)(t.Context(), args); err != nil {
				t.Error(err)
			}
		})
		var got struct {
			URL    string
			Public bool
		}
		if err := json.Unmarshal([]byte(out), &got); err != nil {
			t.Fatal(err)
		}
		if c.action == "report" {
			if got.Public || got.URL != securityURL || strings.Contains(got.URL, "alice/tool") {
				t.Fatal(out)
			}
			continue
		}
		u, err := url.Parse(got.URL)
		if err != nil || !got.Public || u.Host != "github.com" || u.Path != "/Cirraya-LLC/toy/issues/new" || u.Query().Get("template") != c.template || u.Query().Get("package") != "alice/tool" {
			t.Fatal(out)
		}
	}
	for _, arg := range []string{"gitlab:a/b", "nope", "a/b@v1", "a/b\nbad", "https://x.invalid/space", "owner/repo?x=y", "../project"} {
		if community("submit")(t.Context(), []string{arg}) == nil {
			t.Error(arg)
		}
	}
}
