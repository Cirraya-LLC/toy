package main

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Cirraya-LLC/toy/internal/index"
)

func TestHealthBoundToEntryAndWorksWithoutUpstream(t *testing.T) {
	e := inlSetup(t)
	p := index.Entry{ID: "alice/tool", Source: "fake:alice/tool", Toyfile: inlToyfile("uvtest")}
	e.write(t, p)
	digest := fmt.Sprintf("%x", sha256.Sum256([]byte(p.ID+"\n"+p.Source+"\n"+p.Toyfile)))
	obs := map[string]observation{
		"linux/amd64":  {Status: "known", Tag: "v1.0.0", Issue: "https://github.com/alice/tool/issues/1"},
		"darwin/arm64": {Status: "tested", Tag: "v1.0.0", Issue: "https://invalid.example/other"},
		"darwin/amd64": {Status: "download", Tag: "v1.0.0"},
	}
	file := map[string]any{"version": 1, "checked_at": time.Now().Add(-100 * time.Hour).Format(time.RFC3339),
		"packages": map[string]any{p.ID: map[string]any{"digest": digest, "platforms": obs}}}
	b, err := json.Marshal(file)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(filepath.Dir(e.idx), "health.json"), b, 0644); err != nil {
		t.Fatal(err)
	}
	load := func() string {
		return sgnCaptureStdout(t, func() {
			if err := runHealth(t.Context(), []string{"--json", "uvtest"}); err != nil {
				t.Error(err)
			}
		})
	}
	out := load()
	if !json.Valid([]byte(out)) || !strings.Contains(out, "known") || !strings.Contains(out, "download") || !strings.Contains(out, "issues/1") || strings.Contains(out, "invalid.example") || !strings.Contains(out, "\"stale\": true") {
		t.Fatal(out)
	}
	p.Source = "fake:changed/tool"
	e.write(t, p)
	if got := load(); !strings.Contains(got, "\"health\": null") {
		t.Fatal("report followed a changed index pointer", got)
	}
}
