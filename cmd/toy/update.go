package main

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"github.com/Cirraya-LLC/toy/internal/fetch"
	"github.com/Cirraya-LLC/toy/internal/ref"
	"github.com/Cirraya-LLC/toy/internal/store"
	"github.com/Cirraya-LLC/toy/internal/ui"
)

const defaultJobs = 4

type concurrentKey struct{}

// parallel writes one result per position, preserving input order even when
// transfers finish in a different order. A failed package never cancels its
// neighbours. Cancellation does stop the queue.
func parallel[T any](ctx context.Context, n, jobs int, work func(context.Context, int) T) ([]T, error) {
	if jobs < 1 || jobs > 16 {
		return nil, errors.New("--jobs must be between 1 and 16")
	}
	out := make([]T, n)
	if n == 0 {
		return out, nil
	}
	jobs = min(n, jobs)
	if jobs > 1 {
		ctx = context.WithValue(ctx, concurrentKey{}, true)
	}
	queue := make(chan int)
	var wg sync.WaitGroup
	for range jobs {
		wg.Go(func() {
			for i := range queue {
				if ctx.Err() != nil {
					return
				}
				out[i] = work(ctx, i)
			}
		})
	}
send:
	for i := range n {
		select {
		case queue <- i:
		case <-ctx.Done():
			break send
		}
	}
	close(queue)
	wg.Wait()
	return out, ctx.Err()
}

func downloadProgress(ctx context.Context) fetch.Sink {
	if ctx.Value(concurrentKey{}) != nil {
		return nil
	}
	return ui.NewProgress()
}

type updateResult struct {
	ID        string `json:"id"`
	Installed string `json:"installed"`
	Candidate string `json:"candidate,omitempty"`
	Status    string `json:"status"`
	Error     string `json:"error,omitempty"`
}

func runUpdate(ctx context.Context, args []string) error   { return updates(ctx, args, false) }
func runOutdated(ctx context.Context, args []string) error { return updates(ctx, args, true) }

func updates(ctx context.Context, args []string, outdated bool) error {
	name := "update"
	if outdated {
		name = "outdated"
	}
	fs := newFlagSet(name)
	dry := outdated
	if !outdated {
		fs.BoolVar(&dry, "dry-run", false, "show candidate versions without downloading artifacts")
	}
	asJSON := fs.Bool("json", false, "print results as JSON")
	jobs := fs.Int("jobs", defaultJobs, "concurrent checks or upgrades (1-16)")
	if err := insParseFlags(fs, args); err != nil {
		return err
	}
	if fs.NArg() > 1 {
		return errUsage
	}
	st, cfg, err := openStore()
	if err != nil {
		return err
	}
	var todo []store.Manifest
	if fs.NArg() == 1 {
		m, err := st.FindByName(fs.Arg(0))
		if err != nil {
			return err
		}
		todo = []store.Manifest{m}
	} else if todo, err = st.ListManifests(); err != nil {
		return err
	}
	ctx = withIndexes(ctx, st, cfg)
	results, err := parallel(ctx, len(todo), *jobs, func(ctx context.Context, i int) updateResult {
		m := todo[i]
		result := updateResult{ID: m.ID, Installed: m.Tag}
		if err := updateOne(ctx, st, cfg, m, dry, &result); err != nil {
			result.Status = "failed"
			result.Error = ui.SafeText(err.Error())
			ui.Error("%s: %v", m.ID, err)
		}
		return result
	})
	if err != nil {
		return err
	}
	count := map[string]int{}
	rows := make([]updateResult, 0, len(todo))
	for _, r := range results {
		count[r.Status]++
		if outdated && (r.Status == "current" || r.Status == "fixed") {
			continue
		}
		rows = append(rows, r)
		if !*asJSON && (dry || r.Status != "upgraded") && r.Status != "failed" {
			ui.Info("%s  %s → %s  (%s)", r.ID, qryOr(r.Installed, "—"), qryOr(r.Candidate, "—"), r.Status)
		}
	}
	if *asJSON {
		if err := writeJSON(map[string]any{"format": jsonFormatVersion, "dry_run": dry, "results": rows, "summary": count}); err != nil {
			return err
		}
	} else {
		action := "upgraded"
		if dry {
			action = "available"
			ui.Info("Preview only. Release files and checksums are verified during installation.")
		}
		ui.Info("%d %s, %d already current, %d pinned, %d fixed URL, %d failed", count[action], action, count["current"], count["pinned"], count["fixed"], count["failed"])
	}
	if count["failed"] > 0 {
		return fmt.Errorf("%d package(s) could not be %s", count["failed"], map[bool]string{true: "checked", false: "upgraded"}[dry])
	}
	return nil
}

var insErrUpToDate = errors.New("already up to date")

func updateOne(ctx context.Context, st *store.Store, cfg store.Config, m store.Manifest, dry bool, result *updateResult) error {
	if m.Pinned {
		result.Status = "pinned"
		return nil
	}
	if m.Tag == "" {
		result.Status = "fixed"
		return nil
	}
	r, err := ref.Parse(manifestRef(m))
	if err != nil {
		return err
	}
	res, err := resolve(ctx, st, cfg, r)
	// Only an actual delisting justifies trying the original host. A failure
	// to fetch a particular release is not evidence of a delisting.
	if errors.Is(err, errNotIndexed) && m.IndexID != "" {
		ui.Warn("%s is no longer indexed, trying its original source %s", m.Name, m.ID)
		r, err = ref.Parse(m.ID)
		if err != nil {
			return err
		}
		res, err = resolve(ctx, st, cfg, r)
	}
	if err != nil {
		return err
	}
	result.Candidate = res.Tag
	if insSourceChanged(&m, res) {
		return fmt.Errorf("the source of %s changed from %s to %s; check it before reinstalling", m.Name, m.ID, insPackageID(res))
	}
	if !insIsNewer(m, res) {
		result.Status = "current"
		return nil
	}
	if dry {
		if insTrustDowngraded(&m, res) {
			return fmt.Errorf("%s would drop a trust level", m.Name)
		}
		if _, err := insItems(res); err != nil {
			return err
		}
		result.Status = "available"
		return nil
	}
	ui.Step("%s %s → %s", m.Name, m.Tag, res.Tag)
	err = insPerformOrPrevious(ctx, st, cfg, r, res, &m, false)
	if errors.Is(err, insErrUpToDate) {
		result.Status = "current"
		result.Candidate = m.Tag
		return nil
	}
	if err != nil {
		return err
	}
	actual, err := st.LoadManifest(m.ID)
	if err != nil {
		return err
	}
	result.Candidate = actual.Tag
	result.Status = "upgraded"
	return nil
}
