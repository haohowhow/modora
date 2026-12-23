package unattended

import (
	"regexp"
	"sort"
	"strings"
)

var validArgumentName = regexp.MustCompile(`^[^\x00-\x1f\x7f{}:,"'\\=]+$`)

type argumentDecl struct {
	hasDefault bool
}

type scriptEntry struct {
	scriptType string
	definition string
}

type mitmLine struct {
	operator string // append, insert, override
	hosts    []string
}

type moduleSummary struct {
	sections       map[string]bool
	contentLines   int
	args           map[string]argumentDecl
	argsMalformed  bool
	scripts        map[string]scriptEntry
	mitmLines      []mitmLine
	mitmHosts      map[string]string // hostname -> operator
	skipCertVerify bool
}

// AssessChange compares a previous accepted module revision against a candidate
// revision and reports risks that require pausing unattended auto-publish.
//
// An empty previous string means there is no trusted baseline yet; risks present
// in the candidate (scripts, cron, MITM hosts, disabled certificate verification)
// are then treated as newly introduced.
func AssessChange(previous, next string) ChangeAssessment {
	prev := summarizeModule(previous)
	cur := summarizeModule(next)

	var risks []RiskFinding
	add := func(code RiskCode, message string, details ...string) {
		sort.Strings(details)
		risks = append(risks, RiskFinding{Code: code, Message: message, Details: details})
	}

	if cur.contentLines == 0 && len(cur.scripts) == 0 && len(cur.mitmHosts) == 0 {
		add(RiskEmptyModule, "candidate module has no effective section content")
	}

	// Scripts: added or changed script definitions are treated as new script sources.
	var newScripts, changedScripts, newCron []string
	for name, entry := range cur.scripts {
		old, existed := prev.scripts[name]
		switch {
		case !existed:
			newScripts = append(newScripts, name)
			if entry.scriptType == "cron" {
				newCron = append(newCron, name)
			}
		case old.definition != entry.definition:
			changedScripts = append(changedScripts, name)
			if entry.scriptType == "cron" && old.scriptType != "cron" {
				newCron = append(newCron, name)
			}
		}
	}
	if len(newScripts) > 0 || len(changedScripts) > 0 {
		details := make([]string, 0, len(newScripts)+len(changedScripts))
		for _, name := range newScripts {
			details = append(details, "new:"+name)
		}
		for _, name := range changedScripts {
			details = append(details, "changed:"+name)
		}
		add(RiskNewScript, "candidate introduces or changes script sources", details...)
	}
	if len(newCron) > 0 {
		sort.Strings(newCron)
		for _, name := range newCron {
			add(RiskNewCron, "candidate introduces a scheduled script", name)
		}
	}

	// MITM: adding hostnames or changing how an existing hostname is applied expands scope.
	var mitmDetails []string
	for host, op := range cur.mitmHosts {
		oldOp, existed := prev.mitmHosts[host]
		if !existed {
			mitmDetails = append(mitmDetails, "added:"+host)
		} else if oldOp != op {
			mitmDetails = append(mitmDetails, "operator:"+host+":"+oldOp+"->"+op)
		}
	}
	if len(mitmDetails) > 0 {
		add(RiskExpandMITM, "candidate expands or changes MITM hostname scope", mitmDetails...)
	}

	if cur.skipCertVerify && !prev.skipCertVerify {
		add(RiskDisableCertVerify, "candidate disables TLS certificate verification")
	}

	if cur.argsMalformed {
		add(RiskParamMigration, "candidate has an unparseable #!arguments declaration")
	}
	var removedArgs, addedRequiredArgs []string
	for name := range prev.args {
		if _, ok := cur.args[name]; !ok {
			removedArgs = append(removedArgs, name)
		}
	}
	for name, decl := range cur.args {
		old, ok := prev.args[name]
		if !ok {
			if !decl.hasDefault {
				addedRequiredArgs = append(addedRequiredArgs, name)
			}
			continue
		}
		if old.hasDefault && !decl.hasDefault {
			addedRequiredArgs = append(addedRequiredArgs, name)
		}
	}
	if len(removedArgs) > 0 || len(addedRequiredArgs) > 0 {
		details := make([]string, 0, len(removedArgs)+len(addedRequiredArgs))
		for _, name := range removedArgs {
			details = append(details, "removed:"+name)
		}
		for _, name := range addedRequiredArgs {
			details = append(details, "new-required:"+name)
		}
		add(RiskParamMigration, "candidate removes arguments or introduces required arguments", details...)
	}

	return ChangeAssessment{
		Blocking: len(risks) > 0,
		Risks:    risks,
	}
}

func summarizeModule(raw string) moduleSummary {
	summary := moduleSummary{
		sections: make(map[string]bool),
		args:     make(map[string]argumentDecl),
		scripts:  make(map[string]scriptEntry),
	}
	text := normalizeText(raw)
	if text == "" {
		return summary
	}

	section := ""
	for _, line := range strings.Split(text, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}

		if strings.HasPrefix(trimmed, "#!") {
			if eq := strings.IndexByte(trimmed[2:], '='); eq > 0 {
				key := strings.ToLower(strings.TrimSpace(trimmed[2 : 2+eq]))
				if key == "arguments" {
					parseArguments(trimmed[2+eq+1:], &summary)
				}
			}
			continue
		}
		if strings.HasPrefix(trimmed, "#") || strings.HasPrefix(trimmed, "//") || strings.HasPrefix(trimmed, ";") {
			continue
		}
		if strings.HasPrefix(trimmed, "[") && strings.HasSuffix(trimmed, "]") {
			section = strings.ToLower(strings.TrimSpace(trimmed[1 : len(trimmed)-1]))
			summary.sections[section] = true
			continue
		}

		summary.contentLines++
		switch section {
		case "script":
			parseScriptLine(trimmed, &summary)
		case "mitm":
			parseMITMLine(trimmed, &summary)
		case "general":
			parseGeneralLine(trimmed, &summary)
		}
	}
	return summary
}

func normalizeText(raw string) string {
	text := strings.TrimPrefix(raw, "\uFEFF")
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	return text
}

func parseArguments(declList string, summary *moduleSummary) {
	if strings.TrimSpace(declList) == "" {
		return
	}
	parts, malformed := splitTopLevelComma(declList)
	for _, rawDecl := range parts {
		decl := strings.TrimSpace(rawDecl)
		if decl == "" || malformed {
			summary.argsMalformed = true
			if decl == "" {
				continue
			}
		}
		name, _, hasDefault := strings.Cut(decl, ":")
		name = strings.TrimSpace(name)
		if !validArgumentName.MatchString(name) {
			summary.argsMalformed = true
			continue
		}
		summary.args[name] = argumentDecl{hasDefault: hasDefault}
	}
}

// splitTopLevelComma splits on commas that are not inside quotes or braces.
func splitTopLevelComma(s string) ([]string, bool) {
	var parts []string
	var cur strings.Builder
	var quote rune
	braceDepth := 0
	malformed := false
	for _, r := range s {
		switch {
		case quote != 0:
			cur.WriteRune(r)
			if r == quote {
				quote = 0
			}
		case r == '"' || r == '\'':
			quote = r
			cur.WriteRune(r)
		case r == '{':
			braceDepth++
			cur.WriteRune(r)
		case r == '}':
			if braceDepth > 0 {
				braceDepth--
			}
			cur.WriteRune(r)
		case r == ',' && braceDepth == 0:
			parts = append(parts, cur.String())
			cur.Reset()
		default:
			cur.WriteRune(r)
		}
	}
	if quote != 0 || braceDepth != 0 {
		malformed = true
	}
	parts = append(parts, cur.String())
	return parts, malformed
}

func parseScriptLine(line string, summary *moduleSummary) {
	name, rawDef, ok := strings.Cut(line, "=")
	if !ok {
		return
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return
	}
	fields, _ := splitTopLevelComma(rawDef)
	normalized := make([]string, 0, len(fields))
	scriptType := ""
	for i, field := range fields {
		field = strings.TrimSpace(field)
		if field == "" {
			continue
		}
		key, value, hasVal := strings.Cut(field, "=")
		if hasVal {
			key = strings.ToLower(strings.TrimSpace(key))
			value = strings.TrimSpace(value)
			if key == "type" && scriptType == "" {
				unq := value
				if len(unq) >= 2 && ((unq[0] == '"' && unq[len(unq)-1] == '"') || (unq[0] == '\'' && unq[len(unq)-1] == '\'')) {
					unq = unq[1 : len(unq)-1]
				}
				scriptType = strings.ToLower(strings.TrimSpace(unq))
			}
			normalized = append(normalized, key+"="+value)
		} else if i == 0 {
			scriptType = strings.ToLower(field)
			normalized = append(normalized, field)
		} else {
			normalized = append(normalized, field)
		}
	}
	if scriptType == "" && len(normalized) > 0 {
		scriptType = strings.ToLower(normalized[0])
	}
	summary.scripts[name] = scriptEntry{
		scriptType: scriptType,
		definition: strings.Join(normalized, ","),
	}
}

func parseMITMLine(line string, summary *moduleSummary) {
	key, value, ok := strings.Cut(line, "=")
	if !ok {
		return
	}
	key = strings.ToLower(strings.TrimSpace(key))
	value = strings.TrimSpace(value)
	switch key {
	case "hostname":
		parseHostnameValue(value, summary)
	case "skip-server-cert-verify":
		summary.skipCertVerify = summary.skipCertVerify || isTruthy(value)
	}
}

func parseHostnameValue(value string, summary *moduleSummary) {
	op := "override"
	rest := value
	upper := strings.ToUpper(strings.TrimSpace(value))
	switch {
	case strings.HasPrefix(upper, "%APPEND%"):
		op = "append"
		rest = strings.TrimSpace(value[len("%APPEND%"):])
	case strings.HasPrefix(upper, "%INSERT%"):
		op = "insert"
		rest = strings.TrimSpace(value[len("%INSERT%"):])
	}
	var hosts []string
	hostsRaw, _ := splitTopLevelComma(rest)
	for _, host := range hostsRaw {
		if h := strings.TrimSpace(host); h != "" {
			hosts = append(hosts, h)
		}
	}
	if len(hosts) == 0 {
		return
	}
	summary.mitmLines = append(summary.mitmLines, mitmLine{operator: op, hosts: hosts})
	if summary.mitmHosts == nil {
		summary.mitmHosts = make(map[string]string)
	}
	for _, host := range hosts {
		summary.mitmHosts[host] = op
	}
}

func parseGeneralLine(line string, summary *moduleSummary) {
	key, value, ok := strings.Cut(line, "=")
	if !ok {
		return
	}
	if strings.ToLower(strings.TrimSpace(key)) == "skip-server-cert-verify" {
		summary.skipCertVerify = summary.skipCertVerify || isTruthy(value)
	}
}

func isTruthy(raw string) bool {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}
