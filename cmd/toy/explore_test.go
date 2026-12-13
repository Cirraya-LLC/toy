package main

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Cirraya-LLC/toy/internal/index"
)

func TestExploreCollections(t *testing.T) {
	e := inlSetup(t)
	p := index.Entry{ID: "alice/tool", Source: "fake:alice/tool", Stars: 23}
	e.write(t, p)
	stamp := time.Now().Add(-time.Hour).Format(time.RFC3339)
	write := func(name, metadata string) {
		data := fmt.Sprintf(`{"version":1,"checked_at":%q,"packages":{"alice/tool":%s}}`, stamp, metadata)
		if err := os.WriteFile(filepath.Join(filepath.Dir(e.idx), name+".json"), []byte(data), 0644); err != nil {
			t.Fatal(err)
		}
	}
	write("catalog", fmt.Sprintf(`{"featured":true,"added_at":%q}`, stamp))
	sum := fmt.Sprintf("%x", sha256.Sum256([]byte(p.ID+"\n"+p.Source+"\n")))
	write("health", fmt.Sprintf(`{"digest":%q,"platforms":{"darwin/arm64":{"status":"tested"},"linux/amd64":{"status":"download"}}}`, sum))
	check := func(collection, platform string, want int) {
		t.Helper()
		out := sgnCaptureStdout(t, func() {
			if err := runExplore(t.Context(), []string{"--json", "--collection", collection, "--platform", platform}); err != nil {
				t.Error(err)
			}
		})
		var r struct{ Results []exploreHit }
		if err := json.Unmarshal([]byte(out), &r); err != nil || len(r.Results) != want {
			t.Errorf("%s %s got %s", collection, platform, out)
		} else if collection == "tested" && want > 0 && (len(r.Results[0].Tested) != 1 || r.Results[0].Tested[0] != platform) {
			t.Errorf("missing test platform: %s", out)
		}
	}
	for _, c := range []string{"picks", "new", "gems", "all"} {
		check(c, "", 1)
	}
	check("tested", "darwin/arm64", 1)
	check("tested", "linux", 0)
	stamp = time.Now().Add(-8 * 24 * time.Hour).Format(time.RFC3339)
	write("catalog", fmt.Sprintf(`{"added_at":%q}`, stamp))
	check("new", "", 0)
	check("picks", "", 0)
	if runExplore(t.Context(), []string{"--collection", "bogus"}) == nil {
		t.Fatal("invalid filter")
	}
}
