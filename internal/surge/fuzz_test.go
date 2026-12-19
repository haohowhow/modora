package surge

import (
	"os"
	"path/filepath"
	"testing"
)

func FuzzParse(f *testing.F) {
	seeds := []string{
		"#!name=A\n#!arguments=policy:DIRECT\n[Rule]\nDOMAIN,a.example.com,{{{policy}}}\n[MITM]\nhostname = %APPEND% a.example.com\n",
		"\uFEFF#!name=B\r\n[Script]\nx = type=cron, script-path=https://example.com/x.js\r\n",
		"[Proxy]\n[Foo]\nca-p12 = x\n{{{bad}}}",
		"",
	}
	for _, seed := range seeds {
		f.Add(seed)
	}
	if raw, err := os.ReadFile(filepath.Join("..", "..", "testdata", "inputs", "a.sgmodule")); err == nil {
		f.Add(string(raw))
	}
	f.Fuzz(func(t *testing.T, raw string) {
		parsed := Parse(raw)
		if len(parsed.SectionsPresent) < 0 {
			t.Fatal("unreachable")
		}
		_ = Render(raw, map[string]string{"policy": "REJECT"})
		result, err := Compile(CompileRequest{
			SubscriptionName: "Fuzz",
			Modules:          []ModuleInput{{InstanceID: "m", Alias: "M", Enabled: true, Raw: []byte(raw)}},
		})
		if err != nil {
			t.Fatalf("Compile returned error: %v", err)
		}
		again, _ := Compile(CompileRequest{
			SubscriptionName: "Fuzz",
			Modules:          []ModuleInput{{InstanceID: "m", Alias: "M", Enabled: true, Raw: []byte(raw)}},
		})
		if result.SHA256 != again.SHA256 || string(result.Output) != string(again.Output) {
			t.Fatal("compile output is not deterministic")
		}
	})
}
