package main

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"

	"github.com/Cirraya-LLC/toy/internal/ref"
	"github.com/Cirraya-LLC/toy/internal/ui"
)

const securityURL = "https://github.com/Cirraya-LLC/toy/blob/main/SECURITY.md#6-reporting-a-vulnerability"

// A form URL lets the user review a public submission in their own GitHub
// session. The client never needs a GitHub token or a browser launcher.
func community(action string) func(context.Context, []string) error {
	return func(_ context.Context, args []string) error {
		fs := qryFlags(action)
		asJSON := fs.Bool("json", false, "print the form URL as JSON")
		kind := "recommend"
		if action == "feedback" {
			fs.StringVar(&kind, "kind", kind, "recommend, problem or delist")
		}
		if err := insParseFlags(fs, args); err != nil {
			return err
		}
		if fs.NArg() != 1 {
			return errUsage
		}
		arg := fs.Arg(0)
		r, err := ref.Parse(arg)
		if err != nil || r.Kind == ref.KindURL || (r.Kind == ref.KindHost && r.Host != "github") || r.Version != "" || strings.HasPrefix(r.Owner, "-") {
			return errors.New("use owner/repo or github:owner/repo without a version")
		}
		id := r.ID()
		title, template := "toy "+action+": "+id, action+".yml"
		if action == "feedback" {
			switch kind {
			case "recommend":
				title = "recommend: " + id
			case "problem":
				title, template = "stale entry: "+id, "stale-entry.yml"
			case "delist":
				title, template = "delist: "+id, "delist.yml"
			default:
				return errUsage
			}
		}
		link := issueURL + "/new?" + url.Values{"template": {template}, "title": {title}, "package": {id}}.Encode()
		if action == "report" {
			link = securityURL
		}
		if *asJSON {
			return writeJSON(map[string]any{"format": jsonFormatVersion, "id": id, "url": link, "action": action, "public": action != "report"})
		}
		switch action {
		case "claim":
			ui.Info("Publish toy.toml and a signed toy-claim.json together at the latest stable tag.")
			ui.Info("Use toy keygen once, then toy publish --source github:%s > toy-claim.json before tagging.", id)
		case "submit":
			ui.Info("All project sizes are welcome. The index checks licensing and release assets before review.")
		case "report":
			ui.Warn("Keep reports about %s private. Include the affected version and platform. Do not post credentials.", id)
		}
		if action != "report" {
			ui.Info("Review and submit the public form on GitHub. No issue has been posted.")
		}
		_, err = fmt.Println(link)
		return err
	}
}
