package gateway

// Model map + system asset fingerprint: GLM-5.4 is the current entitled
// model (5.3-Flash is no longer offered), so aliases resolve there, and
// mac_ping_system.json must stay byte-identical to the ZCode 4.0.0 asset —
// a partial edit re-breaks fingerprint parity.

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"testing"

	"zcode2api/internal/config"
)

func TestModelNameMap_GLM54(t *testing.T) {
	want := map[string]string{
		"glm-5.4":           "GLM-5.4",
		"claude-fable-5-1":  "GLM-5.4",
		"fable":             "GLM-5.4",
		"claude-opus-4-8":   "GLM-5.4",
		"claude-opus-5-5":   "GLM-5.4",
		"opus":              "GLM-5.4",
		"claude-sonnet-4-6": "GLM-5.3-Flash",
		"sonnet":            "GLM-5.3-Flash",
		"haiku":             "GLM-5.3-Flash",
	}
	for alias, id := range want {
		if got, ok := modelNameMap[alias]; !ok || got != id {
			t.Errorf("modelNameMap[%q] = %q (present=%v), want %q", alias, got, ok, id)
		}
	}
	for _, gone := range []string{"zcode glm 5.3", "zcode glm 5.3 flash"} {
		if v, ok := modelNameMap[gone]; ok {
			t.Errorf("modelNameMap[%q] = %q still present; upstream 1410002 removed it", gone, v)
		}
	}
}

func TestDefaultModelID_GLM54(t *testing.T) {
	if config.DefaultModelID != "GLM-5.4" {
		t.Errorf("DefaultModelID = %q, want GLM-5.4", config.DefaultModelID)
	}
}

// The embedded system blocks are the ZCode 4.0.0 wire asset (upstream
// 5b910d0). Pin the whole payload by hash — any drift breaks parity.
func TestMacPingSystemAsset_PinnedTo400(t *testing.T) {
	const wantSHA256 = "efe1bdd0688a70a14deaa771553067d8aa2ed571b72296e893bc70bad2693493"
	sum := sha256.Sum256(embeddedSystem)
	if got := hex.EncodeToString(sum[:]); got != wantSHA256 {
		t.Fatalf("mac_ping_system.json sha256 = %s, want %s (ZCode 4.0.0 asset)", got, wantSHA256)
	}
	var blocks []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if err := json.Unmarshal(embeddedSystem, &blocks); err != nil || len(blocks) == 0 {
		t.Fatalf("asset not parseable as ZCode system blocks: %v", err)
	}
}
