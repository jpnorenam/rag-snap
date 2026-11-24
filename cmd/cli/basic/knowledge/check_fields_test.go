package knowledge

import (
	"encoding/json"
	"testing"
)

func TestCheckFieldsRoundTrip(t *testing.T) {
	m := SourceMetadata{SourceID: "a", CheckResult: CheckUpdateAvailable, CheckAt: "2026-11-23 10:00:00", CheckError: ""}
	b, _ := json.Marshal(m)
	var back SourceMetadata
	if err := json.Unmarshal(b, &back); err != nil || back.CheckResult != CheckUpdateAvailable || back.CheckAt != m.CheckAt {
		t.Fatalf("round trip: %+v, %v", back, err)
	}
	if !back.HasUpdate() {
		t.Error("update_available should count as an update")
	}

	// A record written before checks existed reads as never checked.
	var old SourceMetadata
	_ = json.Unmarshal([]byte(`{"source_id":"a","status":"completed"}`), &old)
	if old.CheckResult != "" || old.CheckAt != "" || old.HasUpdate() {
		t.Errorf("old record: %+v", old)
	}
	var raw map[string]any
	b, _ = json.Marshal(SourceMetadata{SourceID: "a"})
	_ = json.Unmarshal(b, &raw)
	for _, k := range []string{"check_result", "check_error", "check_at"} {
		if _, ok := raw[k]; ok {
			t.Errorf("an unchecked source writes %s", k)
		}
	}
	if !(SourceMetadata{CheckResult: CheckRemovedUpstream}).HasUpdate() || (SourceMetadata{CheckResult: CheckUpToDate}).HasUpdate() {
		t.Error("HasUpdate is wrong for removed/up-to-date")
	}

	g := RepoGroup{GroupID: "g", AddedUpstream: 3, CheckAt: "2026-11-23 10:00:00"}
	b, _ = json.Marshal(g)
	var gb RepoGroup
	if err := json.Unmarshal(b, &gb); err != nil || gb.AddedUpstream != 3 || gb.CheckAt != g.CheckAt {
		t.Fatalf("group round trip: %+v, %v", gb, err)
	}
}

func TestSourcesIndexMapsCheckFields(t *testing.T) {
	props := buildSourcesIndexBody()["mappings"].(map[string]any)["properties"].(map[string]any)
	for _, k := range []string{"check_result", "check_error", "check_at", "added_upstream"} {
		if _, ok := props[k]; !ok {
			t.Errorf("sources index lacks a mapping for %s", k)
		}
	}
}
