package unattended

import (
	"reflect"
	"testing"
)

func riskCodes(a ChangeAssessment) []RiskCode {
	codes := make([]RiskCode, 0, len(a.Risks))
	for _, r := range a.Risks {
		codes = append(codes, r.Code)
	}
	return codes
}

func hasRisk(a ChangeAssessment, code RiskCode) bool {
	for _, r := range a.Risks {
		if r.Code == code {
			return true
		}
	}
	return false
}

const baseModule = `#!name=Example
#!arguments=policy:DIRECT,mode
[Rule]
DOMAIN,a.example.com,{{{policy}}}
[MITM]
hostname = %APPEND% a.example.com
`

func TestAssessChangeSafeRuleEdit(t *testing.T) {
	next := `#!name=Example
#!arguments=policy:REJECT,mode
[Rule]
DOMAIN,a.example.com,{{{policy}}}
DOMAIN,b.example.com,DIRECT
[MITM]
hostname = %APPEND% a.example.com
`
	assessment := AssessChange(baseModule, next)
	if assessment.Blocking {
		t.Fatalf("expected safe rule/default edit to pass, got risks: %+v", assessment.Risks)
	}
	if len(assessment.Risks) != 0 {
		t.Fatalf("risks = %+v, want none", assessment.Risks)
	}
}

func TestAssessChangeNewScriptAndCron(t *testing.T) {
	next := baseModule + `[Script]
lazy = type=http-request, pattern=^https://a\.example\.com/, script-path=https://example.com/a.js
daily = type=cron, cronexp=0 8 * * *, script-path=https://example.com/daily.js
`
	assessment := AssessChange(baseModule, next)
	if !assessment.Blocking {
		t.Fatal("expected blocking assessment")
	}
	if !hasRisk(assessment, RiskNewScript) || !hasRisk(assessment, RiskNewCron) {
		t.Fatalf("codes = %v, want NEW_SCRIPT and NEW_CRON", riskCodes(assessment))
	}
}

func TestAssessChangeChangedScriptDefinition(t *testing.T) {
	prev := baseModule + `[Script]
lazy = type=http-request, script-path=https://example.com/a.js
`
	next := baseModule + `[Script]
lazy = type=http-request, script-path=https://example.com/b.js
`
	assessment := AssessChange(prev, next)
	if !hasRisk(assessment, RiskNewScript) {
		t.Fatalf("codes = %v, want NEW_SCRIPT", riskCodes(assessment))
	}
	foundChanged := false
	for _, r := range assessment.Risks {
		if r.Code == RiskNewScript && reflect.DeepEqual(r.Details, []string{"changed:lazy"}) {
			foundChanged = true
		}
	}
	if !foundChanged {
		t.Fatalf("expected changed:lazy detail, got %+v", assessment.Risks)
	}
}

func TestAssessChangeMITMScope(t *testing.T) {
	// Subset and identical host sets are safe.
	assessment := AssessChange(baseModule, baseModule)
	if assessment.Blocking {
		t.Fatalf("identical module should be safe, got %+v", assessment.Risks)
	}

	expanded := baseModule + `hostname = %APPEND% b.example.com
`
	assessment = AssessChange(baseModule, expanded)
	if !hasRisk(assessment, RiskExpandMITM) {
		t.Fatalf("codes = %v, want EXPAND_MITM", riskCodes(assessment))
	}

	operatorChanged := `#!name=Example
#!arguments=policy:DIRECT,mode
[Rule]
DOMAIN,a.example.com,{{{policy}}}
[MITM]
hostname = a.example.com
`
	assessment = AssessChange(baseModule, operatorChanged)
	if !hasRisk(assessment, RiskExpandMITM) {
		t.Fatalf("operator change codes = %v, want EXPAND_MITM", riskCodes(assessment))
	}

	shrink := `#!name=Example
#!arguments=policy:DIRECT,mode
[Rule]
DOMAIN,a.example.com,{{{policy}}}
`
	if assessment := AssessChange(baseModule, shrink); assessment.Blocking {
		t.Fatalf("removing hostname should not flag expansion, got %+v", assessment.Risks)
	}
}

func TestAssessChangeDisableCertVerify(t *testing.T) {
	next := baseModule + `skip-server-cert-verify = true
`
	assessment := AssessChange(baseModule, next)
	if !hasRisk(assessment, RiskDisableCertVerify) {
		t.Fatalf("codes = %v, want DISABLE_CERT_VERIFY", riskCodes(assessment))
	}

	prevDisabled := next
	reevaluated := `#!name=Example
#!arguments=policy:DIRECT,mode
[Rule]
DOMAIN,a.example.com,{{{policy}}}
[MITM]
hostname = %APPEND% a.example.com
skip-server-cert-verify = false
`
	if assessment := AssessChange(prevDisabled, reevaluated); assessment.Blocking {
		t.Fatalf("re-enabling cert verification should be safe, got %+v", assessment.Risks)
	}
}

func TestAssessChangeArgumentMigration(t *testing.T) {
	removed := `#!name=Example
#!arguments=mode
[Rule]
DOMAIN,a.example.com,DIRECT
[MITM]
hostname = %APPEND% a.example.com
`
	if assessment := AssessChange(baseModule, removed); !hasRisk(assessment, RiskParamMigration) {
		t.Fatalf("removed argument codes = %v, want PARAM_MIGRATION", riskCodes(assessment))
	}

	addedRequired := baseModule + `#!arguments=extra
`
	// A second #!arguments line adds a new required declaration in the parser.
	if assessment := AssessChange(baseModule, addedRequired); !hasRisk(assessment, RiskParamMigration) {
		t.Fatalf("new required argument codes = %v, want PARAM_MIGRATION", riskCodes(assessment))
	}

	addedWithDefault := `#!name=Example
#!arguments=policy:DIRECT,mode,extra:value
[Rule]
DOMAIN,a.example.com,{{{policy}}}
[MITM]
hostname = %APPEND% a.example.com
`
	if assessment := AssessChange(baseModule, addedWithDefault); assessment.Blocking {
		t.Fatalf("new argument with default should be safe, got %+v", assessment.Risks)
	}

	extendedWithDefault := `#!name=Example
#!arguments=policy:DIRECT,mode,Feed.AD:true,隐藏顶栏推荐:0
[Rule]
DOMAIN,a.example.com,{{{policy}}}
[MITM]
hostname = %APPEND% a.example.com
`
	if assessment := AssessChange(baseModule, extendedWithDefault); assessment.Blocking {
		t.Fatalf("dotted/unicode arguments with default should be safe, got %+v", assessment.Risks)
	}

	malformed := `#!name=Example
#!arguments=policy:DIRECT,bad{name:1
[Rule]
DOMAIN,a.example.com,{{{policy}}}
`
	if assessment := AssessChange(baseModule, malformed); !hasRisk(assessment, RiskParamMigration) {
		t.Fatalf("malformed argument codes = %v, want PARAM_MIGRATION", riskCodes(assessment))
	}
}

func TestAssessChangeEmptyAndNormalization(t *testing.T) {
	if assessment := AssessChange(baseModule, "#!name=Example\n"); !hasRisk(assessment, RiskEmptyModule) {
		t.Fatalf("codes = %v, want EMPTY_MODULE", riskCodes(assessment))
	}

	bomCRLF := "\uFEFF" + `#!name=Example
#!arguments=policy:DIRECT,mode
[Rule]
DOMAIN,a.example.com,{{{policy}}}
[MITM]
hostname = %APPEND% a.example.com
`
	bomCRLF = replaceAllLF(bomCRLF)
	if assessment := AssessChange(baseModule, bomCRLF); assessment.Blocking {
		t.Fatalf("BOM/CRLF differences should normalize away, got %+v", assessment.Risks)
	}
}

func replaceAllLF(s string) string {
	out := make([]rune, 0, len(s)+8)
	for _, r := range s {
		if r == '\n' {
			out = append(out, '\r', '\n')
		} else {
			out = append(out, r)
		}
	}
	return string(out)
}

func TestAssessChangeDeterministicOrder(t *testing.T) {
	next := baseModule + `[Script]
daily = type=cron, cronexp=0 8 * * *, script-path=https://example.com/daily.js
[MITM]
hostname = %APPEND% b.example.com
skip-server-cert-verify = true
`
	a := AssessChange(baseModule, next)
	b := AssessChange(baseModule, next)
	if !reflect.DeepEqual(a, b) {
		t.Fatalf("assessment not deterministic:\n%+v\n%+v", a, b)
	}
	want := []RiskCode{RiskNewScript, RiskNewCron, RiskExpandMITM, RiskDisableCertVerify}
	if !reflect.DeepEqual(riskCodes(a), want) {
		t.Fatalf("codes = %v, want %v", riskCodes(a), want)
	}
}

func TestAssessChangePolicyEdgeCases(t *testing.T) {
	// // comments must be ignored, case-insensitive #!Arguments parsed, type="cron" recognized,
	// and skip-server-cert-verify uses OR semantics across [General] and [MITM].
	prev := "#!name=Base\n#!Arguments = policy:DIRECT\n[General]\nskip-server-cert-verify = true\n"
	next := "#!name=Base\n#!Arguments = policy:DIRECT\n[General]\nskip-server-cert-verify = true\n[MITM]\nskip-server-cert-verify = false\n[Script]\n// commented = type=cron, script-path=https://example.com/ignored.js\nreal = type=\"cron\", script-path=https://example.com/real.js\n"
	assessment := AssessChange(prev, next)
	codes := riskCodes(assessment)
	if !hasRisk(assessment, RiskNewScript) || !hasRisk(assessment, RiskNewCron) {
		t.Fatalf("expected NEW_SCRIPT and NEW_CRON for quoted type=\"cron\", got %v", codes)
	}
	for _, r := range assessment.Risks {
		if r.Code == RiskNewScript || r.Code == RiskNewCron {
			for _, d := range r.Details {
				if d == "// commented" {
					t.Fatalf("commented script line was not ignored: %+v", r)
				}
			}
		}
	}
	// Turning off in [MITM] while [General] still has true must still count as skipCertVerify=true (no false change).
	onlyMITMOff := "#!name=Base\n#!Arguments = policy:DIRECT\n[General]\nskip-server-cert-verify = true\n[MITM]\nskip-server-cert-verify = false\n"
	if hasRisk(AssessChange(onlyMITMOff, prev), RiskDisableCertVerify) {
		t.Fatalf("expected OR semantics across [General] and [MITM] to avoid spurious DISABLE_CERT_VERIFY")
	}
	// Turning on in [General] triggers DISABLE_CERT_VERIFY even if [MITM] is false.
	cleanPrev := "#!name=Base\n[General]\nskip-server-cert-verify = false\n"
	if !hasRisk(AssessChange(cleanPrev, onlyMITMOff), RiskDisableCertVerify) {
		t.Fatalf("expected DISABLE_CERT_VERIFY when [General] enables skip-server-cert-verify and [MITM] disables it")
	}
}
