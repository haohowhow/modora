package surge

import (
	"strings"
	"testing"
)

func TestPanelSSIDSettingAndRuleSet(t *testing.T) {
	rawA := `#!name=A
[Rule]
RULE-SET,https://rules.example.com/ads.list,REJECT
[Panel]
status = script-name=panel_a,update-interval=600
[SSID Setting]
"My Home WiFi" suspend=true
`
	rawB := `#!name=B
[Rule]
DOMAIN-SET,https://rules.example.com/domains.list,DIRECT
[Panel]
status = script-name=panel_a,update-interval=600
[SSID Setting]
"My Home WiFi" suspend=true
`
	res, err := Compile(CompileRequest{
		SubscriptionName: "M6",
		KnownPolicies:    []string{"DIRECT", "REJECT"},
		Modules: []ModuleInput{
			{InstanceID: "a", Alias: "A", Enabled: true, Raw: []byte(rawA)},
			{InstanceID: "b", Alias: "B", Enabled: true, Raw: []byte(rawB)},
		},
	})
	if err != nil {
		t.Fatalf("Compile: %v", err)
	}
	if res.HasBlockingErrors() {
		t.Fatalf("unexpected blocking errors: %+v", res.Diagnostics)
	}
	out := string(res.Output)
	if !strings.Contains(out, "[Panel]\nstatus = script-name=panel_a,update-interval=600") {
		t.Fatalf("missing deduplicated [Panel]:\n%s", out)
	}
	if !strings.Contains(out, "[SSID Setting]\n\"My Home WiFi\" suspend=true") {
		t.Fatalf("missing deduplicated [SSID Setting]:\n%s", out)
	}

	// Conflicting Panel and SSID Setting must block.
	rawConflict := `#!name=C
[Panel]
status = script-name=panel_c,update-interval=120
[SSID Setting]
"My Home WiFi" suspend=false
`
	resConflict, _ := Compile(CompileRequest{
		SubscriptionName: "M6",
		Modules: []ModuleInput{
			{InstanceID: "a", Alias: "A", Enabled: true, Raw: []byte(rawA)},
			{InstanceID: "c", Alias: "C", Enabled: true, Raw: []byte(rawConflict)},
		},
	})
	codes := diagCodeSet(resConflict.Diagnostics)
	if !codes[diagPanelConflict] || !codes[diagSSIDSettingConflict] {
		t.Fatalf("expected PANEL_CONFLICT and SSID_SETTING_CONFLICT, got %+v", resConflict.Diagnostics)
	}
}

func TestOverridesAndHitCounts(t *testing.T) {
	raw := `#!name=Base
[Rule]
DOMAIN,ad.example.com,REJECT
DOMAIN,keep.example.com,DIRECT
[MITM]
hostname = %APPEND% a.example.com
`
	res, err := Compile(CompileRequest{
		SubscriptionName: "OvTest",
		Modules:          []ModuleInput{{InstanceID: "m1", Alias: "Base", Enabled: true, Raw: []byte(raw)}},
		Overrides: []OverrideRule{
			{ID: "ov1", Enabled: true, Section: "Rule", Action: "append", Value: "DOMAIN,extra.example.com,PROXY", Comment: "add extra"},
			{ID: "ov2", Enabled: true, Section: "Rule", Action: "remove", MatchType: "contains", Match: "ad.example.com", Comment: "drop ad"},
			{ID: "ov3", Enabled: true, Section: "Rule", Action: "replace", MatchType: "regex", Match: `keep\.example\.com,DIRECT$`, Value: "keep.example.com,PROXY", Comment: "switch keep"},
			{ID: "ov4", Enabled: true, Section: "MITM", Action: "append", Value: "hostname = %APPEND% b.example.com, a.example.com", Comment: "mitm host"},
			{ID: "ov5", Enabled: true, Section: "Rule", Action: "remove", MatchType: "exact", Match: "DOMAIN,nope.example.com,DIRECT", Comment: "no match"},
			{ID: "ov6", Enabled: false, Section: "Rule", Action: "append", Value: "DOMAIN,disabled.example.com,DIRECT"},
		},
	})
	if err != nil {
		t.Fatalf("Compile: %v", err)
	}
	if res.HasBlockingErrors() {
		t.Fatalf("unexpected errors: %+v", res.Diagnostics)
	}
	out := string(res.Output)
	if strings.Contains(out, "ad.example.com") || strings.Contains(out, "disabled.example.com") {
		t.Fatalf("removed/disabled rule present:\n%s", out)
	}
	if !strings.Contains(out, "DOMAIN,keep.example.com,PROXY") || !strings.Contains(out, "DOMAIN,extra.example.com,PROXY") {
		t.Fatalf("expected replaced and appended rules:\n%s", out)
	}
	if !strings.Contains(out, "hostname = %APPEND% a.example.com, b.example.com") {
		t.Fatalf("expected merged MITM append override:\n%s", out)
	}
	if len(res.OverrideHits) != 5 {
		t.Fatalf("OverrideHits len = %d, want 5: %+v", len(res.OverrideHits), res.OverrideHits)
	}
	if res.OverrideHits[0].Hits != 1 || res.OverrideHits[1].Hits != 1 || res.OverrideHits[2].Hits != 1 || res.OverrideHits[3].Hits != 1 || res.OverrideHits[4].Hits != 0 {
		t.Fatalf("unexpected hit counts: %+v", res.OverrideHits)
	}

	// Forbidden and invalid overrides block compilation.
	resBad, _ := Compile(CompileRequest{
		SubscriptionName: "BadOv",
		Modules:          []ModuleInput{{InstanceID: "m1", Alias: "Base", Enabled: true, Raw: []byte(raw)}},
		Overrides: []OverrideRule{
			{ID: "b1", Enabled: true, Section: "Proxy", Action: "append", Value: "DIRECT = direct"},
			{ID: "b2", Enabled: true, Section: "MITM", Action: "append", Value: "ca-p12 = secret"},
			{ID: "b3", Enabled: true, Section: "Rule", Action: "remove", MatchType: "regex", Match: "[unclosed"},
		},
	})
	codes := diagCodeSet(resBad.Diagnostics)
	if !codes[diagOverrideForbidden] || !codes[diagOverrideInvalid] {
		t.Fatalf("expected OVERRIDE_FORBIDDEN and OVERRIDE_INVALID, got %+v", resBad.Diagnostics)
	}
}

func TestScriptLockingAndExtractScriptRefs(t *testing.T) {
	raw := `#!name=Scripts
#!arguments=host:scripts.example.com
[Script]
my_script = type=http-request, pattern=^https://a\.com, script-path="https://{{{host}}}/js/demo.js"
rel_script = type=generic, script-path=sub/local.js
`
	mods := []ModuleInput{{
		InstanceID: "m1",
		Alias:      "Scripts",
		Enabled:    true,
		SourceURL:  "https://modules.example.com/dir/s.sgmodule",
		Raw:        []byte(raw),
	}}
	refs := ExtractScriptRefs(mods)
	if len(refs) != 2 {
		t.Fatalf("ExtractScriptRefs = %+v, want 2", refs)
	}
	if refs[0].ScriptName != "my_script" || refs[0].URL != "https://scripts.example.com/js/demo.js" {
		t.Fatalf("refs[0] = %+v", refs[0])
	}
	if refs[1].ScriptName != "rel_script" || refs[1].URL != "https://modules.example.com/dir/sub/local.js" {
		t.Fatalf("refs[1] = %+v", refs[1])
	}

	pinned := "https://modora.example.com/sub-asset/abc/deadbeef.js"
	res, err := Compile(CompileRequest{
		SubscriptionName: "Locked",
		Modules:          mods,
		LockedScripts: map[string]string{
			"https://scripts.example.com/js/demo.js": pinned,
		},
	})
	if err != nil {
		t.Fatalf("Compile: %v", err)
	}
	if res.HasBlockingErrors() {
		t.Fatalf("unexpected errors: %+v", res.Diagnostics)
	}
	out := string(res.Output)
	if !strings.Contains(out, `script-path="`+pinned+`"`) {
		t.Fatalf("expected locked script-path with preserved quotes:\n%s", out)
	}
}
