package main

import (
	"context"
	"fmt"
	"maps"
	"runtime"
	"slices"
	"strings"

	"github.com/Cirraya-LLC/toy/internal/ref"
)

type plannedInstall struct {
	ref ref.Ref
	res *resolved
	err error
}

// Resolve the whole list before activating anything. Duplicate sources and
// conflicting commands have no deterministic winner in a concurrent batch.
// Refuse both requests, but let unrelated tools finish.
func planInstalls(ctx context.Context, n, jobs int, prepare func(context.Context, int) (ref.Ref, *resolved, error)) ([]plannedInstall, error) {
	plans, err := parallel(ctx, n, jobs, func(ctx context.Context, i int) plannedInstall {
		r, res, err := prepare(ctx, i)
		return plannedInstall{ref: r, res: res, err: err}
	})
	if err != nil || n < 2 {
		return plans, err
	}
	owners := map[string]int{}
	reserve := func(i int, key, label string) {
		if first, ok := owners[key]; ok && first != i {
			problem := fmt.Errorf("%s conflicts between requests %d and %d; install these separately", label, first+1, i+1)
			plans[first].err = problem
			plans[i].err = problem
			return
		}
		owners[key] = i
	}
	for i, p := range plans {
		if p.err != nil {
			continue
		}
		id := insPackageID(p.res)
		if p.ref.Kind != ref.KindURL {
			id = strings.ToLower(id)
		}
		reserve(i, "source:"+id, "package source")
		tf := p.res.Toyfile
		commands := tf.Bin
		if tf.IsScript() {
			commands = tf.Script
		}
		for _, cmd := range slices.Sorted(maps.Keys(commands)) {
			if runtime.GOOS == "darwin" {
				cmd = strings.ToLower(cmd)
			}
			reserve(i, "command:"+cmd, "command "+cmd)
		}
	}
	return plans, nil
}

func applyHashes(items []insItem, expected map[string]string) error {
	if expected == nil {
		return nil
	}
	if len(items) != len(expected) {
		return fmt.Errorf("the number of assets differs from the saved release")
	}
	for i := range items {
		it := &items[i]
		sum := expected[it.name]
		if sum == "" || it.want != "" && !strings.EqualFold(sum, it.want) {
			return fmt.Errorf("the saved checksum for %s disagrees with the release", it.name)
		}
		it.want = sum
	}
	return nil
}
