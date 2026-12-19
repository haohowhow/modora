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
