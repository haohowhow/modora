package surge

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func loadFixture(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read fixture %s: %v", path, err)
	}
	return string(raw)
}

func goldenRequest(t *testing.T, rawA, rawB string) CompileRequest {
	t.Helper()
	return CompileRequest{
		SubscriptionName: "Modora Daily",
		Modules: []ModuleInput{
			{
				InstanceID: "m_a",
				Alias:      "A",
				Enabled:    true,
				Raw:        []byte(rawA),
				Arguments:  map[string]string{"policy": "REJECT"},
			},
			{
				InstanceID: "m_b",
				Alias:      "B",
				Enabled:    true,
				Raw:        []byte(rawB),
				Arguments:  map[string]string{},
			},
		},
	}
}

func TestCompileGoldenFixture(t *testing.T) {
	dir := filepath.Join("..", "..", "testdata")
	rawA := loadFixture(t, filepath.Join(dir, "inputs", "a.sgmodule"))
	rawB := loadFixture(t, filepath.Join(dir, "inputs", "b.sgmodule"))
	want := loadFixture(t, filepath.Join(dir, "golden", "daily.sgmodule"))

	result, err := Compile(goldenRequest(t, rawA, rawB))
	if err != nil {
		t.Fatalf("Compile: %v", err)
	}
	if result.HasBlockingErrors() {
		t.Fatalf("unexpected blocking diagnostics: %+v", result.Diagnostics)
	}
	if !bytes.Equal(result.Output, []byte(want)) {
		t.Fatalf("output mismatch:\n--- got ---\n%s\n--- want ---\n%s", result.Output, want)
	}
	if result.SHA256 == "" {
		t.Fatal("expected SHA256")
	}
}

func TestCompileRegressionSwapOrder(t *testing.T) {
	dir := filepath.Join("..", "..", "testdata")
	rawA := loadFixture(t, filepath.Join(dir, "inputs", "a.sgmodule"))
	rawB := loadFixture(t, filepath.Join(dir, "inputs", "b.sgmodule"))
	req := goldenRequest(t, rawA, rawB)
	req.Modules[0], req.Modules[1] = req.Modules[1], req.Modules[0]

	result, err := Compile(req)
	if err != nil {
		t.Fatalf("Compile: %v", err)
	}
	want := "#!name=Modora Daily\n\n[Rule]\nDOMAIN,b.example.com,DIRECT\nDOMAIN,a.example.com,REJECT\n\n[MITM]\nhostname = %APPEND% b.example.com, a.example.com\n"
	if string(result.Output) != want {
		t.Fatalf("output:\n%s\nwant:\n%s", result.Output, want)
	}
}

func TestCompileRegressionRemoveA(t *testing.T) {
	dir := filepath.Join("..", "..", "testdata")
	rawA := loadFixture(t, filepath.Join(dir, "inputs", "a.sgmodule"))
	rawB := loadFixture(t, filepath.Join(dir, "inputs", "b.sgmodule"))
	req := goldenRequest(t, rawA, rawB)
	req.Modules = req.Modules[1:]

	result, err := Compile(req)
	if err != nil {
		t.Fatalf("Compile: %v", err)
	}
	if bytes.Contains(result.Output, []byte("a.example.com")) {
		t.Fatalf("removed module still present:\n%s", result.Output)
	}
	want := "#!name=Modora Daily\n\n[Rule]\nDOMAIN,b.example.com,DIRECT\n\n[MITM]\nhostname = %APPEND% b.example.com\n"
	if string(result.Output) != want {
		t.Fatalf("output:\n%s\nwant:\n%s", result.Output, want)
	}
}

func TestCompileRegressionUndeclaredPlaceholderBlocked(t *testing.T) {
	dir := filepath.Join("..", "..", "testdata")
	rawA := loadFixture(t, filepath.Join(dir, "inputs", "a.sgmodule"))
	rawB := loadFixture(t, filepath.Join(dir, "inputs", "b.sgmodule"))
	rawB = loadFixture(t, filepath.Join(dir, "inputs", "b.sgmodule"))
	rawB = string(bytes.ReplaceAll([]byte(rawB), []byte("{{{policy}}}"), []byte("{{{Policy}}}")))

	result, err := Compile(goldenRequest(t, rawA, rawB))
	if err != nil {
		t.Fatalf("Compile: %v", err)
	}
	if !result.HasBlockingErrors() {
		t.Fatalf("expected blocking error for undeclared placeholder: %+v", result.Diagnostics)
	}
	found := false
	for _, d := range result.Diagnostics {
		if d.Code == diagUndeclaredArg && d.InstanceID == "m_b" {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected UNDECLARED_ARG diagnostic on m_b, got %+v", result.Diagnostics)
	}
}

func TestParseMetadataAndNormalize(t *testing.T) {
	raw := "\uFEFF#!name= Demo \r\n#!desc=desc\r\n#!arguments=policy:DIRECT,api_token:\r\n#!arguments-desc=args\r\n[Rule]\r\nDOMAIN,a.example.com,{{{policy}}}\r\n"
	parsed := Parse(raw)
	if parsed.UpstreamName != "Demo" || parsed.UpstreamDesc != "desc" || parsed.ArgumentsDesc != "args" {
		t.Fatalf("metadata = %+v", parsed)
	}
	if len(parsed.ArgumentDefs) != 2 {
		t.Fatalf("argument defs = %+v", parsed.ArgumentDefs)
	}
	if parsed.ArgumentDefs[0].Name != "policy" || !parsed.ArgumentDefs[0].HasDefault || parsed.ArgumentDefs[0].DefaultValue == nil || *parsed.ArgumentDefs[0].DefaultValue != "DIRECT" {
		t.Fatalf("policy def = %+v", parsed.ArgumentDefs[0])
	}
	if parsed.ArgumentDefs[1].Name != "api_token" || !parsed.ArgumentDefs[1].HasDefault || parsed.ArgumentDefs[1].DefaultValue == nil || *parsed.ArgumentDefs[1].DefaultValue != "" || !parsed.ArgumentDefs[1].SuggestedSensitive {
		t.Fatalf("api_token def = %+v", parsed.ArgumentDefs[1])
	}
	if len(parsed.Placeholders) != 1 || parsed.Placeholders[0].Name != "policy" || parsed.Placeholders[0].Line != 6 {
		t.Fatalf("placeholders = %+v", parsed.Placeholders)
	}
	if bytes.Contains([]byte(parsed.NormalizedRaw), []byte("\r")) {
		t.Fatal("NormalizedRaw still contains CR")
	}
}

func TestCompileMergeRulesAndConflicts(t *testing.T) {
	rawA := `#!name=A
[General]
ipv6 = true
[Host]
example.com = 1.1.1.1
[Script]
shared = type=http-request, script-path=https://example.com/a.js
[Rule]
DOMAIN,a.example.com,DIRECT
`
	rawB := `#!name=B
[General]
ipv6 = true
[Host]
example.com = public-ip-example
[Script]
shared = type=http-request, script-path=https://example.com/b.js
[Rule]
DOMAIN,b.example.com,REJECT
`
	result, err := Compile(CompileRequest{
		SubscriptionName: "Test",
		Modules: []ModuleInput{
			{InstanceID: "a", Alias: "A", Enabled: true, Raw: []byte(rawA)},
			{InstanceID: "b", Alias: "B", Enabled: true, Raw: []byte(rawB)},
		},
	})
	if err != nil {
		t.Fatalf("Compile: %v", err)
	}
	if !result.HasBlockingErrors() {
		t.Fatalf("expected conflicts, got %+v", result.Diagnostics)
	}
	codes := map[string]bool{}
	for _, d := range result.Diagnostics {
		codes[d.Code] = true
	}
	for _, want := range []string{diagDuplicateScript, diagHostConflict} {
		if !codes[want] {
			t.Errorf("missing diagnostic %s in %+v", want, result.Diagnostics)
		}
	}
	for _, raw := range []string{rawA, rawB} {
		_ = raw
	}
}

func TestCompileRejectsForbiddenAndUnsupportedSections(t *testing.T) {
	raw := `#!name=Bad
[Proxy]
DIRECT = direct
[Foo]
bar = baz
[MITM]
ca-p12 = abc
hostname = %APPEND% a.example.com
`
	result, err := Compile(CompileRequest{
		SubscriptionName: "Bad",
		Modules:          []ModuleInput{{InstanceID: "m", Alias: "Bad", Enabled: true, Raw: []byte(raw)}},
	})
	if err != nil {
		t.Fatalf("Compile: %v", err)
	}
	if !result.HasBlockingErrors() {
		t.Fatal("expected blocking errors")
	}
	codes := map[string]bool{}
	for _, d := range result.Diagnostics {
		codes[d.Code] = true
	}
	for _, want := range []string{diagForbiddenSection, diagUnsupportedSection, diagMITMForbiddenField} {
		if !codes[want] {
			t.Errorf("missing diagnostic %s", want)
		}
	}
}

func diagCodeSet(diags []Diagnostic) map[string]bool {
	out := make(map[string]bool, len(diags))
	for _, d := range diags {
		out[d.Code] = true
	}
	return out
}

func TestParseQuotedBraceAndMalformedArguments(t *testing.T) {
	raw := "#!name=Args\n#!arguments=url:https://example.com:443/a,label:\"a,b\",zero:01,flag:false,empty:,req\n"
	parsed := Parse(raw)
	if len(parsed.InvalidArgumentDecls) != 0 {
		t.Fatalf("unexpected invalid decls: %+v", parsed.InvalidArgumentDecls)
	}
	if len(parsed.ArgumentDefs) != 6 {
		t.Fatalf("argument defs count = %d, want 6: %+v", len(parsed.ArgumentDefs), parsed.ArgumentDefs)
	}
	if *parsed.ArgumentDefs[0].DefaultValue != "https://example.com:443/a" {
		t.Errorf("url default = %q", *parsed.ArgumentDefs[0].DefaultValue)
	}
	if *parsed.ArgumentDefs[1].DefaultValue != `"a,b"` {
		t.Errorf("label default = %q", *parsed.ArgumentDefs[1].DefaultValue)
	}
	if *parsed.ArgumentDefs[2].DefaultValue != "01" || *parsed.ArgumentDefs[3].DefaultValue != "false" {
		t.Errorf("zero/flag defaults = %q / %q", *parsed.ArgumentDefs[2].DefaultValue, *parsed.ArgumentDefs[3].DefaultValue)
	}
	if !parsed.ArgumentDefs[4].HasDefault || *parsed.ArgumentDefs[4].DefaultValue != "" {
		t.Errorf("empty default = %+v", parsed.ArgumentDefs[4])
	}
	if parsed.ArgumentDefs[5].HasDefault || parsed.ArgumentDefs[5].DefaultValue != nil {
		t.Errorf("req should have no default = %+v", parsed.ArgumentDefs[5])
	}

	for _, bad := range []string{
		"#!arguments=a:\"unterminated\n",
		"#!arguments=a:{1,2\n",
		"#!arguments=a:1,\n",
		"#!arguments=a:1,,b:2\n",
	} {
		p := Parse(bad)
		if len(p.InvalidArgumentDecls) == 0 {
			t.Errorf("expected invalid decl for %q", bad)
		}
		res, _ := Compile(CompileRequest{
			SubscriptionName: "Bad",
			Modules:          []ModuleInput{{InstanceID: "m", Alias: "Bad", Enabled: true, Raw: []byte(bad)}},
		})
		if !diagCodeSet(res.Diagnostics)[diagInvalidArgumentDecl] {
			t.Errorf("expected INVALID_ARG_DECL for %q, got %+v", bad, res.Diagnostics)
		}
	}
}

func TestSystemAndRequirementEvaluation(t *testing.T) {
	cases := []struct {
		name        string
		raw         string
		platform    string
		coreVersion string
		wantCode    string
		wantBlocked bool
	}{
		{"system match", "#!name=S\n#!system=iOS,macOS\n[Rule]\nDOMAIN,a.com,DIRECT\n", "ios", "5.24", "", false},
		{"system unknown", "#!name=S\n#!system=iOS\n[Rule]\nDOMAIN,a.com,DIRECT\n", "", "5.24", diagSystemUnknown, true},
		{"system incompatible", "#!name=S\n#!system=macOS\n[Rule]\nDOMAIN,a.com,DIRECT\n", "ios", "5.24", diagSystemIncompatible, true},
		{"system unsupported", "#!name=S\n#!system=windows\n[Rule]\nDOMAIN,a.com,DIRECT\n", "ios", "5.24", diagUnsupportedSystem, true},
		{"req pass compound", "#!name=R\n#!requirement=CORE_VERSION >= 5.24 && (SYSTEM == iOS || SYSTEM == macOS) && !(SYSTEM == tvOS)\n[Rule]\nDOMAIN,a.com,DIRECT\n", "ios", "5.24.1", "", false},
		{"req unmet version", "#!name=R\n#!requirement=CORE_VERSION >= 6.0\n[Rule]\nDOMAIN,a.com,DIRECT\n", "ios", "5.24", diagRequirementUnmet, true},
		{"req missing core", "#!name=R\n#!requirement=CORE_VERSION >= 5.24\n[Rule]\nDOMAIN,a.com,DIRECT\n", "ios", "", diagRequirementUnmet, true},
		{"req unsupported var", "#!name=R\n#!requirement=SYSTEM_VERSION >= 17\n[Rule]\nDOMAIN,a.com,DIRECT\n", "ios", "5.24", diagUnsupportedRequirement, true},
		{"req bad syntax", "#!name=R\n#!requirement=CORE_VERSION = 5.24\n[Rule]\nDOMAIN,a.com,DIRECT\n", "ios", "5.24", diagUnsupportedRequirement, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res, err := Compile(CompileRequest{
				SubscriptionName: "Test",
				Platform:         tc.platform,
				CoreVersion:      tc.coreVersion,
				Modules:          []ModuleInput{{InstanceID: "m", Alias: "M", Enabled: true, Raw: []byte(tc.raw)}},
			})
			if err != nil {
				t.Fatalf("Compile: %v", err)
			}
			if res.HasBlockingErrors() != tc.wantBlocked {
				t.Fatalf("blocked = %v, want %v (diags=%+v)", res.HasBlockingErrors(), tc.wantBlocked, res.Diagnostics)
			}
			if tc.wantCode != "" && !diagCodeSet(res.Diagnostics)[tc.wantCode] {
				t.Fatalf("missing code %s in %+v", tc.wantCode, res.Diagnostics)
			}
		})
	}
}

func TestRulePolicyExtractionOverlapAndUnverified(t *testing.T) {
	if got := extractRulePolicy("AND,((DOMAIN,a.com),(DEST-PORT,443)),PROXY"); got != "PROXY" {
		t.Fatalf("AND rule policy = %q, want PROXY", got)
	}
	if got := extractRulePolicy("FINAL,DIRECT"); got != "DIRECT" {
		t.Fatalf("FINAL rule policy = %q, want DIRECT", got)
	}
	if got := extractRulePolicy("IP-CIDR,1.1.1.1/32,DIRECT,no-resolve"); got != "DIRECT" {
		t.Fatalf("IP-CIDR rule policy = %q, want DIRECT", got)
	}

	raw := "#!name=Overlap\n[Rule]\nDOMAIN,a.com,DIRECT\nDOMAIN,a.com,REJECT\n[URL Rewrite]\n^https://a\\.com https://b.com 302\n^https://a\\.com https://c.com 302\n"
	res, err := Compile(CompileRequest{
		SubscriptionName: "Test",
		Modules:          []ModuleInput{{InstanceID: "m", Alias: "M", Enabled: true, Raw: []byte(raw)}},
	})
	if err != nil {
		t.Fatalf("Compile: %v", err)
	}
	if res.HasBlockingErrors() {
		t.Fatalf("unexpected blocking errors: %+v", res.Diagnostics)
	}
	codes := diagCodeSet(res.Diagnostics)
	if !codes[diagPolicyListUnverified] {
		t.Errorf("expected POLICY_LIST_UNVERIFIED info diagnostic: %+v", res.Diagnostics)
	}
	if !codes[diagMatchOverlap] {
		t.Errorf("expected MATCH_OVERLAP warning: %+v", res.Diagnostics)
	}
	if len(res.SourceMap) != 4 {
		t.Fatalf("source map len = %d, want 4: %+v", len(res.SourceMap), res.SourceMap)
	}
	if res.SourceMap[0].Section != "Rule" || res.SourceMap[0].SourceLine != 3 || res.SourceMap[0].OutputLine != 4 {
		t.Fatalf("unexpected first source map entry: %+v", res.SourceMap[0])
	}
}

func TestRelativePathsAndDuplicateScriptExecution(t *testing.T) {
	raw := "#!name=Scripts\n[Script]\ns1 = type=http-request, pattern=^https://a.com, script-path=scripts/a.js\ns2 = type=http-request, pattern=^https://a.com, script-path=scripts/a.js\n[Map Local]\n^https://a.com/data data-file=data/resp.json\n"
	// Missing SourceURL blocks both relative paths.
	resMissing, _ := Compile(CompileRequest{
		SubscriptionName: "Test",
		Modules:          []ModuleInput{{InstanceID: "m", Alias: "M", Enabled: true, Raw: []byte(raw)}},
	})
	if !diagCodeSet(resMissing.Diagnostics)[diagRelativePathUnresolved] {
		t.Fatalf("expected RELATIVE_PATH_UNRESOLVED: %+v", resMissing.Diagnostics)
	}

	// Valid SourceURL resolves relative paths to HTTPS (query stripped) and warns on duplicate script exec.
	resOK, _ := Compile(CompileRequest{
		SubscriptionName: "Test",
		Modules: []ModuleInput{{
			InstanceID: "m",
			Alias:      "M",
			Enabled:    true,
			SourceURL:  "https://modules.example.com/dir/mod.sgmodule?token=secret",
			Raw:        []byte(raw),
		}},
	})
	if resOK.HasBlockingErrors() {
		t.Fatalf("unexpected blocking errors: %+v", resOK.Diagnostics)
	}
	out := string(resOK.Output)
	if !bytes.Contains([]byte(out), []byte("https://modules.example.com/dir/scripts/a.js")) ||
		!bytes.Contains([]byte(out), []byte("https://modules.example.com/dir/data/resp.json")) {
		t.Fatalf("relative paths not resolved:\n%s", out)
	}
	if bytes.Contains([]byte(out), []byte("secret")) {
		t.Fatalf("source query leaked into output:\n%s", out)
	}
	if !diagCodeSet(resOK.Diagnostics)[diagDuplicateScriptExec] {
		t.Errorf("expected DUPLICATE_SCRIPT_EXECUTION warning: %+v", resOK.Diagnostics)
	}
}

func TestMITMStrictnessCertVerifyAndRenderInjection(t *testing.T) {
	// %APPEND% preserves wildcards, exclusions, and ports.
	resAppend, _ := Compile(CompileRequest{
		SubscriptionName: "Test",
		Modules: []ModuleInput{
			{InstanceID: "a", Alias: "A", Enabled: true, Raw: []byte("#!name=A\n[MITM]\nhostname = %APPEND% *.a.com, -skip.a.com, api.a.com:8443\n")},
			{InstanceID: "b", Alias: "B", Enabled: true, Raw: []byte("#!name=B\n[MITM]\nhostname = %append% *.b.com, *.a.com\n")},
		},
	})
	if resAppend.HasBlockingErrors() {
		t.Fatalf("unexpected error: %+v", resAppend.Diagnostics)
	}
	wantMITM := "hostname = %APPEND% *.a.com, -skip.a.com, api.a.com:8443, *.b.com"
	if !bytes.Contains(resAppend.Output, []byte(wantMITM)) {
		t.Fatalf("MITM append output = %s, want %s", resAppend.Output, wantMITM)
	}

	// Pure %INSERT% merges cleanly.
	resInsert, _ := Compile(CompileRequest{
		SubscriptionName: "Test",
		Modules: []ModuleInput{
			{InstanceID: "a", Alias: "A", Enabled: true, Raw: []byte("#!name=A\n[MITM]\nhostname = %INSERT% a.com\n")},
			{InstanceID: "b", Alias: "B", Enabled: true, Raw: []byte("#!name=B\n[MITM]\nhostname = %INSERT% b.com\n")},
		},
	})
	if resInsert.HasBlockingErrors() || !bytes.Contains(resInsert.Output, []byte("hostname = %INSERT% a.com, b.com")) {
		t.Fatalf("MITM insert failed: %s diags=%+v", resInsert.Output, resInsert.Diagnostics)
	}

	// Mixed operators & unknown MITM field & DISABLE_CERT_VERIFY risk.
	resBad, _ := Compile(CompileRequest{
		SubscriptionName: "Test",
		Modules: []ModuleInput{
			{InstanceID: "a", Alias: "A", Enabled: true, Raw: []byte("#!name=A\n[MITM]\nhostname = %APPEND% a.com\nunknown-opt = true\nskip-server-cert-verify = true\n")},
			{InstanceID: "b", Alias: "B", Enabled: true, Raw: []byte("#!name=B\n[MITM]\nhostname = %INSERT% b.com\n")},
		},
	})
	codes := diagCodeSet(resBad.Diagnostics)
	if !codes[diagMITMMixedOperator] || !codes[diagMITMUnsupportedField] {
		t.Fatalf("expected mixed operator and unsupported field: %+v", resBad.Diagnostics)
	}
	foundRisk := false
	for _, r := range resBad.Risks {
		if r.Code == "DISABLE_CERT_VERIFY" {
			foundRisk = true
		}
	}
	if !foundRisk {
		t.Fatalf("expected DISABLE_CERT_VERIFY risk: %+v", resBad.Risks)
	}

	// Conflicting overrides block.
	resOverride, _ := Compile(CompileRequest{
		SubscriptionName: "Test",
		Modules: []ModuleInput{
			{InstanceID: "a", Alias: "A", Enabled: true, Raw: []byte("#!name=A\n[MITM]\nhostname = a.com\n")},
			{InstanceID: "b", Alias: "B", Enabled: true, Raw: []byte("#!name=B\n[MITM]\nhostname = b.com\n")},
		},
	})
	if !diagCodeSet(resOverride.Diagnostics)[diagMITMMixedOperator] {
		t.Fatalf("expected MITM_MIXED_OPERATOR on conflicting overrides: %+v", resOverride.Diagnostics)
	}

	// Post-render section injection is blocked.
	resInject, _ := Compile(CompileRequest{
		SubscriptionName: "Test",
		Modules: []ModuleInput{
			{
				InstanceID: "a", Alias: "A", Enabled: true,
				Raw:       []byte("#!name=A\n#!arguments=line:ok\n[Rule]\n{{{line}}}\n"),
				Arguments: map[string]string{"line": "[Proxy]"},
			},
		},
	})
	if !diagCodeSet(resInject.Diagnostics)[diagRenderStructureInvalid] {
		t.Fatalf("expected RENDER_STRUCTURE_INVALID on section injection: %+v", resInject.Diagnostics)
	}
}
