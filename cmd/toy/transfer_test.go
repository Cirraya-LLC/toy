package main

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Cirraya-LLC/toy/internal/index"
	"github.com/Cirraya-LLC/toy/internal/sign"
	"github.com/Cirraya-LLC/toy/internal/store"
)

func newDestination(t *testing.T, source *store.Store) *store.Store {
	t.Helper()
	cfg, err := source.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("TOY_HOME", t.TempDir())
	st, err := store.Open("")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SaveConfig(cfg); err != nil {
		t.Fatal(err)
	}
	return st
}

func exportedList(t *testing.T) string {
	t.Helper()
	return sgnCaptureStdout(t, func() {
		if err := runExport(t.Context(), nil); err != nil {
			t.Error(err)
		}
	})
}

func listFile(t *testing.T, in bundle) string {
	t.Helper()
	file := filepath.Join(t.TempDir(), "tools.json")
	data, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, data, 0600); err != nil {
		t.Fatal(err)
	}
	return file
}

func TestBatchInstallConflictsAndFailureIsolation(t *testing.T) {
	e := inlSetup(t)
	var entries []index.Entry
	for _, name := range []string{"one", "two", "three", "four"} {
		e.publishBare(t, "alice", name, "v1.0.0")
		command := "cmd" + name
		if name == "four" {
			command = "cmdthree"
		}
		entries = append(entries, index.Entry{ID: "alice/" + name, Source: "fake:alice/" + name, Toyfile: inlToyfile(command)})
	}
	b, err := json.Marshal(index.Index{Version: 1, Packages: entries})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(e.idx, b, 0644); err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	st, _, err := openStore()
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range [][]string{{"--jobs", "0", "cmdone"}, {"--version", "v1.0.0", "cmdone", "cmdtwo"}, {"--force", "cmdone", "cmdtwo"}, {"cmdone", "--reinstall"}, {"cmdone", "alice/one@v1.0.0"}, {"alice/three", "alice/four"}} {
		if runInstall(ctx, bad) == nil {
			t.Fatalf("accepted %q", bad)
		}
		if ms, err := st.ListManifests(); err != nil || len(ms) != 0 {
			t.Fatal(ms, err)
		}
	}
	if err := runInstall(ctx, []string{"--jobs", "3", "cmdone", "missing/tool", "cmdtwo@v1.0.0"}); err == nil {
		t.Fatal("batch did not report failure")
	}
	if ms, err := st.ListManifests(); err != nil || len(ms) != 2 {
		t.Fatal(ms, err)
	}
	if err := runPin(ctx, []string{"cmdone"}); err != nil {
		t.Fatal(err)
	}
	list, err := decodeBundle(strings.NewReader(exportedList(t)))
	if err != nil {
		t.Fatal(err)
	}
	target := newDestination(t, st)
	if err := runImport(ctx, []string{"--jobs", "2", listFile(t, list)}); err != nil {
		t.Fatal(err)
	}
	if ms, err := target.ListManifests(); err != nil || len(ms) != 2 || !ms[0].Pinned || ms[1].Pinned {
		t.Fatal(ms, err)
	}
}

func TestExportImportRoundTrip(t *testing.T) {
	e, st, _ := releaseFixture(t)
	ctx := t.Context()
	if err := runPin(ctx, []string{"holdme"}); err != nil {
		t.Fatal(err)
	}
	data := exportedList(t)
	for _, path := range []string{e.home, e.fh.root, "file://", "key.sec", "[bin]"} {
		if strings.Contains(data, path) {
			t.Fatalf("export contains %q", path)
		}
	}
	b, err := decodeBundle(strings.NewReader(data))
	if err != nil || len(b.Packages) != 1 {
		t.Fatal(data, err)
	}
	p := b.Packages[0]
	if p.Ref != "alice/tool" || p.Source != "fake:alice/tool" || p.Tag != "v1.0.0" || !p.Pinned || len(p.Hashes) != 1 || p.Trust != store.TrustIndexed {
		t.Fatal(p)
	}
	path := filepath.Join(t.TempDir(), "tools.json")
	if err := runExport(ctx, []string{"--output", path}); err != nil {
		t.Fatal(err)
	}
	if err := runExport(ctx, []string{"--output", path}); !errors.Is(err, os.ErrExist) {
		t.Fatal("overwrote export", err)
	}
	if s, err := os.Stat(path); err != nil || s.Mode().Perm() != 0600 {
		t.Fatal(s, err)
	}
	target := newDestination(t, st)
	preview := sgnCaptureStdout(t, func() {
		if err := runImport(ctx, []string{"--dry-run", "--json", path}); err != nil {
			t.Error(err)
		}
	})
	if !json.Valid([]byte(preview)) || !strings.Contains(preview, "would_install") {
		t.Fatal(preview)
	}
	if ms, err := target.ListManifests(); err != nil || len(ms) != 0 {
		t.Fatal(ms, err)
	}
	if cache, err := target.CacheEntries(); err != nil || len(cache) != 0 {
		t.Fatal(cache, err)
	}
	if err := runImport(ctx, []string{path}); err != nil {
		t.Fatal(err)
	}
	if got := exportedList(t); got != data {
		t.Fatalf("want %s got %s", data, got)
	}
	if err := runUnpin(ctx, []string{"holdme"}); err != nil {
		t.Fatal(err)
	}
	if err := runImport(ctx, []string{path}); err != nil {
		t.Fatal(err)
	}
	if m, err := target.FindByName("holdme"); err != nil || !m.Pinned || m.Tag != "v1.0.0" {
		t.Fatal(m, err)
	}
	if err := runInstall(ctx, []string{"holdme@v2.0.0"}); err == nil {
		t.Fatal("lost imported hold")
	}
	b.Packages[0].Pinned = false
	if err := runImport(ctx, []string{listFile(t, b)}); err != nil {
		t.Fatal(err)
	}
	if m, err := target.FindByName("holdme"); err != nil || !m.Pinned {
		t.Fatal("import silently removed hold", m, err)
	}
}

func TestImportRejectsSourceRecipeAndChecksumDrift(t *testing.T) {
	e, st, _ := releaseFixture(t)
	b, err := decodeBundle(strings.NewReader(exportedList(t)))
	if err != nil {
		t.Fatal(err)
	}
	target := newDestination(t, st)
	check := func(want string) {
		t.Helper()
		var problem error
		result := sgnCaptureStdout(t, func() { problem = runImport(t.Context(), []string{"--json", listFile(t, b)}) })
		if problem == nil || !json.Valid([]byte(result)) || !strings.Contains(result, want) {
			t.Fatal(problem, result)
		}
		if ms, err := target.ListManifests(); err != nil || len(ms) != 0 {
			t.Fatal(ms, err)
		}
	}
	p := index.Entry{ID: "alice/tool", Source: "fake:other/tool", Toyfile: inlToyfile("holdme")}
	e.write(t, p)
	check("source differs")
	p.Source = "fake:alice/tool"
	p.Toyfile = inlToyfile("another")
	e.write(t, p)
	check("toy.toml changed")
	p.Toyfile = inlToyfile("holdme")
	e.write(t, p)
	b.Packages[0].Trust = store.TrustHost
	check("trust would drop")
	b.Packages[0].Trust = store.TrustIndexed
	b.Packages[0].Hashes["audtool"] = strings.Repeat("0", 64)
	check("checksum mismatch")
	b.Packages[0].Platform = "linux/armv6"
	check("checksum mismatch") // same asset on a different platform
}

func TestTransferSignedAndDirect(t *testing.T) {
	e := inlSetup(t)
	e.fh.publish(t, "alice", "tool", "v1.0.0", inlBody)
	key, err := sign.Generate()
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(e.rawToyfile("alice", "tool", "v1.0.0"))
	if err != nil {
		t.Fatal(err)
	}
	entry := index.Entry{ID: "alice/tool", Source: "fake:alice/tool", Key: hex.EncodeToString(key.Public)}
	entry.Sig = sign.Sign(key.Private, sign.EntryMessage(entry.ID, entry.Source, raw))
	e.write(t, entry)
	st, _, err := openStore()
	if err != nil {
		t.Fatal(err)
	}
	for _, route := range []string{entry.ID, entry.Source} {
		newDestination(t, st)
		if err := runInstall(t.Context(), []string{route}); err != nil {
			t.Fatal(err)
		}
		b, err := decodeBundle(strings.NewReader(exportedList(t)))
		if err != nil {
			t.Fatal(err)
		}
		if b.Packages[0].Ref != route {
			t.Fatal(b)
		}
		dst := newDestination(t, st)
		if err := runImport(t.Context(), []string{listFile(t, b)}); err != nil {
			t.Fatal(err)
		}
		m, err := dst.FindByName("audtool")
		if err != nil {
			t.Fatal(err)
		}
		if route == entry.Source {
			if m.Trust != store.TrustHost || b.Packages[0].Key != "" {
				t.Fatal(m)
			}
			continue
		}
		if m.Trust != store.TrustSigned || b.Packages[0].Key != entry.Key {
			t.Fatal(m)
		}
		b.Packages[0].Key = strings.Repeat("1", 64)
		if runImport(t.Context(), []string{"--dry-run", listFile(t, b)}) == nil {
			t.Fatal("wrong signing key")
		}
	}
}

func TestBundleValidationAndURLPrivacy(t *testing.T) {
	_, st, m := releaseFixture(t)
	data := exportedList(t)
	b, err := decodeBundle(strings.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"{}", data + data, strings.Replace(data, "fake:alice/tool", "file:///tmp/toy.toml", 1),
		strings.Replace(data, "v1.0.0", "../release", 1), strings.Replace(data, "fake:alice/tool", "https://x.invalid/toy.toml", 1),
		strings.Replace(data, "alice/tool", "tool", 1), strings.Replace(data, "\"packages\":", "\"mirrors\": [], \"packages\":", 1),
		strings.Replace(data, "\"format\": 1", "\"format\": 2", 1)} {
		if _, err := decodeBundle(strings.NewReader(bad)); err == nil {
			t.Fatalf("accepted %q", bad)
		}
	}
	b.Packages = append(b.Packages, b.Packages[0])
	dup, _ := json.Marshal(b)
	if _, err := decodeBundle(bytes.NewReader(dup)); err == nil {
		t.Fatal("duplicate")
	}
	m.ID = "https://example.invalid/tool?private=do-not-export"
	m.IndexID, m.Tag = "", ""
	if err := st.SaveManifest(m); err != nil {
		t.Fatal(err)
	}
	if err := runExport(t.Context(), nil); err == nil || strings.Contains(err.Error(), "do-not-export") {
		t.Fatal(err)
	}
	out := sgnCaptureStdout(t, func() {
		if err := runExport(t.Context(), []string{"--skip-urls"}); err != nil {
			t.Error(err)
		}
	})
	if out != data || strings.Contains(out, "do-not-export") {
		t.Fatal(out)
	}
}
