package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Cirraya-LLC/toy/internal/index"
	"github.com/Cirraya-LLC/toy/internal/store"
)

func releaseFixture(t *testing.T) (*inlEnv, *store.Store, store.Manifest) {
	t.Helper()
	e := inlSetup(t)
	e.publishBare(t, "alice", "tool", "v1.0.0")
	e.write(t, index.Entry{ID: "alice/tool", Source: "fake:alice/tool", Toyfile: inlToyfile("holdme")})
	if err := runInstall(t.Context(), []string{"holdme"}); err != nil {
		t.Fatal(err)
	}
	st, _, err := openStore()
	if err != nil {
		t.Fatal(err)
	}
	m, err := st.FindByName("holdme")
	if err != nil {
		t.Fatal(err)
	}
	e.publishBare(t, "alice", "tool", "v2.0.0")
	if err := os.WriteFile(filepath.Join(e.fh.root, "alice", "tool", "rel", "v2.0.0", "audtool"), []byte("two"), 0644); err != nil {
		t.Fatal(err)
	}
	return e, st, m
}

func TestUpdatesPinsAndOfflineRollback(t *testing.T) {
	e, st, first := releaseFixture(t)
	ctx := t.Context()
	check := func(tag, body string, pinned bool) store.Manifest {
		t.Helper()
		m, err := st.FindByName("holdme")
		if err != nil || m.Tag != tag || m.Pinned != pinned || len(m.Links) != 1 {
			t.Fatalf("manifest %+v, err %v", m, err)
		}
		b, err := os.ReadFile(m.Links[0])
		if err != nil || string(b) != body {
			t.Fatalf("command %q err %v", b, err)
		}
		return m
	}
	versions := sgnCaptureStdout(t, func() {
		if err := runVersions(ctx, []string{"--json", "holdme"}); err != nil {
			t.Error(err)
		}
	})
	var got struct{ Tags []string }
	if err := json.Unmarshal([]byte(versions), &got); err != nil || !slices.Equal(got.Tags, []string{"v2.0.0", "v1.0.0"}) {
		t.Fatalf("tags %s, err %v", versions, err)
	}
	for _, cmd := range []struct {
		fn   func(context.Context, []string) error
		args []string
	}{
		{runUpdate, []string{"--dry-run", "--json"}}, {runOutdated, []string{"--json", "holdme"}},
	} {
		out := sgnCaptureStdout(t, func() {
			if err := cmd.fn(ctx, cmd.args); err != nil {
				t.Error(err)
			}
		})
		if !json.Valid([]byte(out)) || !strings.Contains(out, "v2.0.0") || !strings.Contains(out, "available") {
			t.Fatalf("preview %q", out)
		}
		check("v1.0.0", inlBody, false)
		cached, err := st.CacheEntries()
		if err != nil || len(cached) != 1 {
			t.Fatal("preview downloaded artifacts", cached, err)
		}
	}
	if err := runPin(ctx, []string{"holdme"}); err != nil {
		t.Fatal(err)
	}
	if err := runUpdate(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if err := runInstall(ctx, []string{"--force", "holdme@v2.0.0"}); err == nil {
		t.Fatal("force bypassed pin")
	}
	check("v1.0.0", inlBody, true)
	if err := runUnpin(ctx, []string{"alice/tool"}); err != nil {
		t.Fatal(err)
	}
	if err := runUpdate(ctx, nil); err != nil {
		t.Fatal(err)
	}
	newer := check("v2.0.0", "two", false)
	if newer.Previous == nil || newer.Previous.Tag != first.Tag {
		t.Fatalf("no rollback receipt: %+v", newer)
	}
	if err := runInstall(ctx, []string{"--reinstall", "holdme"}); err != nil {
		t.Fatal(err)
	}
	if removed, _, err := st.PruneCache(false); err != nil || removed != 0 {
		t.Fatal("pruned a required release", removed, err)
	}
	if err := os.Rename(e.fh.root, e.fh.root+"-gone"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Rename(e.fh.root+"-gone", e.fh.root) })
	if err := os.Remove(e.idx); err != nil {
		t.Fatal(err)
	}
	if err := runRollback(ctx, []string{"holdme"}); err != nil {
		t.Fatal(err)
	}
	check("v1.0.0", inlBody, false)
	if err := os.WriteFile(filepath.Join(st.CacheDir(), newer.SHA256), []byte("corrupt"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := runRollback(ctx, []string{"holdme"}); err == nil {
		t.Fatal("accepted corrupt cached bytes")
	}
	check("v1.0.0", inlBody, false)
}

func TestUpgradeFailureLeavesOldCommands(t *testing.T) {
	e, st, first := releaseFixture(t)
	// A new script is blocked by another command after an earlier one has
	// already been replaced. Restore both its symlink and its ownership.
	dir := filepath.Join(e.fh.root, "alice", "tool", "raw", "v2.0.0")
	for _, file := range []string{"a.sh", "b.sh"} {
		if err := os.WriteFile(filepath.Join(dir, file), []byte("two"), 0644); err != nil {
			t.Fatal(err)
		}
	}
	e.write(t, index.Entry{ID: "alice/tool", Source: "fake:alice/tool", Toyfile: "name='audtool'\n[script]\nholdme='a.sh'\nzconflict='b.sh'\n"})
	if err := os.WriteFile(filepath.Join(st.BinDir(), "zconflict"), []byte("blocked"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := runUpdate(t.Context(), nil); err == nil {
		t.Fatal("conflicting update succeeded")
	}
	m, err := st.FindByName("holdme")
	if err != nil || m.Tag != first.Tag || !slices.Equal(m.Links, first.Links) {
		t.Fatal(m, err)
	}
	if b, err := os.ReadFile(first.Links[0]); err != nil || string(b) != inlBody {
		t.Fatal(string(b), err)
	}
}

func TestJobsBoundedOrderedAndCancelled(t *testing.T) {
	var active, high atomic.Int32
	got, err := parallel(t.Context(), 12, 3, func(_ context.Context, i int) int {
		cur := active.Add(1)
		defer active.Add(-1)
		for n := high.Load(); cur > n; n = high.Load() {
			if high.CompareAndSwap(n, cur) {
				break
			}
		}
		time.Sleep(time.Millisecond * 8)
		return i
	})
	if err != nil || high.Load() > 3 || high.Load() < 2 {
		t.Fatal(err, high.Load())
	}
	for i, r := range got {
		if i != r {
			t.Fatal(got)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := parallel(ctx, 9, 2, func(context.Context, int) int { t.Error("late work"); return 0 }); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	t.Setenv("TOY_HOME", t.TempDir())
	for _, n := range []int{-1, 0, 17} {
		if err := runUpdate(t.Context(), []string{"--jobs", strconv.Itoa(n)}); err == nil {
			t.Fatal(n)
		}
	}
}
