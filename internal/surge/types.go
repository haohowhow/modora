// Package surge implements pure, deterministic Surge .sgmodule parsing,
// argument substitution, merging, diagnostics, and serialization.
//
// By architectural invariant, this package MUST NOT perform any network or
// database I/O.
package surge

// Severity indicates whether a diagnostic blocks publishing.
type Severity string

const (
	SeverityError   Severity = "error"
	SeverityWarning Severity = "warning"
	SeverityInfo    Severity = "info"
)

// Diagnostic captures a structured, source-located compiler finding.
type Diagnostic struct {
	Code       string   `json:"code"`
	Severity   Severity `json:"severity"`
	InstanceID string   `json:"instance_id,omitempty"`
	Section    string   `json:"section,omitempty"`
	Line       int      `json:"line,omitempty"`
	Message    string   `json:"message"`
	Related    []string `json:"related,omitempty"`
	Suggestion string   `json:"suggestion,omitempty"`
}

// ArgumentDef describes a single #!arguments declaration.
type ArgumentDef struct {
	Name       string  `json:"name"`
	DefaultVal *string `json:"default_value,omitempty"`
}

// ModuleInput is an immutable snapshot of a single module instance passed into Compile.
type ModuleInput struct {
	InstanceID string
	Alias      string
	Enabled    bool
	Raw        []byte
	Arguments  map[string]string
}

// CompileRequest pins every input required for deterministic module compilation.
type CompileRequest struct {
	SubscriptionName string
	Platform         string
	CoreVersion      string
	Modules          []ModuleInput
	KnownPolicies    []string
}

// CompileResult holds the rendered Surge module output and all diagnostics.
type CompileResult struct {
	Output      []byte       `json:"-"`
	SHA256      string       `json:"sha256"`
	Diagnostics []Diagnostic `json:"diagnostics"`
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
