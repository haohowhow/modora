// Package surge implements pure, deterministic Surge .sgmodule parsing,
// argument substitution, merging, diagnostics, and serialization.
//
// By architectural invariant, this package MUST NOT perform any network or
// database I/O.
package surge

// MaxOutputBytes caps the compiled .sgmodule artifact size (2 MiB).
const MaxOutputBytes = 2 * 1024 * 1024

// Severity indicates whether a diagnostic blocks publishing.
type Severity string

const (
	SeverityError   Severity = "error"
	SeverityWarning Severity = "warning"
	SeverityInfo    Severity = "info"
)

// Diagnostic captures a structured, source-located compiler finding.
type Diagnostic struct {
	Code          string   `json:"code"`
	Severity      Severity `json:"severity"`
	InstanceID    string   `json:"instance_id,omitempty"`
	InstanceAlias string   `json:"instance_alias,omitempty"`
	Section       string   `json:"section,omitempty"`
	Line          int      `json:"line,omitempty"`
	Message       string   `json:"message"`
	Related       []string `json:"related,omitempty"`
	Suggestion    string   `json:"suggestion,omitempty"`
}

// ArgumentDef describes a single #!arguments declaration and its references.
type ArgumentDef struct {
	Name               string  `json:"name"`
	DefaultValue       *string `json:"defaultValue,omitempty"`
	HasDefault         bool    `json:"hasDefault"`
	ReferencedLines    []int   `json:"referencedLines"`
	Required           bool    `json:"required"`
	SuggestedSensitive bool    `json:"suggestedSensitive,omitempty"`
}

// InvalidArgumentDecl records a malformed #!arguments entry.
type InvalidArgumentDecl struct {
	Raw  string `json:"raw"`
	Line int    `json:"line"`
}

// PlaceholderRef records a {{{name}}} reference in the module source.
type PlaceholderRef struct {
	Name    string `json:"name"`
	Line    int    `json:"line"`
	Section string `json:"section,omitempty"`
}

// ParsedModule is the deterministic structural view of a module source.
type ParsedModule struct {
	NormalizedRaw        string
	UpstreamName         string
	UpstreamDesc         string
	ArgumentsDesc        string
	System               string
	SystemLine           int
	Requirement          string
	RequirementLine      int
	ArgumentDefs         []ArgumentDef
	InvalidArgumentDecls []InvalidArgumentDecl
	Placeholders         []PlaceholderRef
	SectionsPresent      []string
}

// Risk is a non-diagnostic risk surfaced during compilation (for preview confirmation).
type Risk struct {
	Code          string `json:"code"`
	InstanceID    string `json:"instance_id,omitempty"`
	InstanceAlias string `json:"instance_alias,omitempty"`
	ArgName       string `json:"arg_name,omitempty"`
	Message       string `json:"message"`
	Detail        string `json:"detail"`
}

// SourceMapping maps a line in the compiled output back to its source module line.
type SourceMapping struct {
	OutputLine    int    `json:"output_line"`
	Section       string `json:"section"`
	InstanceID    string `json:"instance_id"`
	InstanceAlias string `json:"instance_alias"`
	SourceLine    int    `json:"source_line"`
}

// ModuleInput is an immutable snapshot of a single module instance passed into Compile.
type ModuleInput struct {
	InstanceID    string
	Alias         string
	Enabled       bool
	SourceURL     string
	Raw           []byte
	Arguments     map[string]string
	SensitiveArgs []string
}

// OverrideRule defines a subscription-local deterministic post-merge rule override.
type OverrideRule struct {
	ID        string `json:"id"`
	Enabled   bool   `json:"enabled"`
	Section   string `json:"section"`
	Action    string `json:"action"`              // "append" | "remove" | "replace"
	MatchType string `json:"matchType,omitempty"` // "exact" | "contains" | "regex"
	Match     string `json:"match,omitempty"`
	Value     string `json:"value,omitempty"`
	Comment   string `json:"comment,omitempty"`
}

// OverrideHit reports how many compiled lines were affected by an override rule.
type OverrideHit struct {
	OverrideID string `json:"overrideId"`
	Comment    string `json:"comment,omitempty"`
	Section    string `json:"section"`
	Action     string `json:"action"`
	Hits       int    `json:"hits"`
}

// ScriptRef identifies an external HTTPS script referenced by a module instance.
type ScriptRef struct {
	ScriptName    string `json:"scriptName"`
	URL           string `json:"url"`
	InstanceID    string `json:"instanceId"`
	InstanceAlias string `json:"instanceAlias"`
	Line          int    `json:"line"`
}

// CompileRequest pins every input required for deterministic module compilation.
type CompileRequest struct {
	SubscriptionName string
	Platform         string
	CoreVersion      string
	Modules          []ModuleInput
	KnownPolicies    []string
	Overrides        []OverrideRule
	LockedScripts    map[string]string
}

// CompileResult holds the rendered Surge module output and all diagnostics.
type CompileResult struct {
	Output       []byte          `json:"-"`
	SHA256       string          `json:"sha256"`
	Diagnostics  []Diagnostic    `json:"diagnostics"`
	Risks        []Risk          `json:"risks,omitempty"`
	SourceMap    []SourceMapping `json:"source_map,omitempty"`
	OverrideHits []OverrideHit   `json:"override_hits,omitempty"`
}

// HasBlockingErrors reports whether any diagnostic has error severity.
func (r CompileResult) HasBlockingErrors() bool {
	for _, d := range r.Diagnostics {
		if d.Severity == SeverityError {
			return true
		}
	}
	return false
}
