package surge

import (
	"regexp"
	"strings"
)

// Normalize normalizes UTF-8 BOM and line endings while preserving content bytes otherwise.
func Normalize(raw string) string {
	text := strings.TrimPrefix(raw, "\uFEFF")
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	return text
}

var (
	argumentNameRE = regexp.MustCompile(`^[^\x00-\x1f\x7f{}:,"'\\=]+$`)
	placeholderRE  = regexp.MustCompile(`\{\{\{([^{}]+)\}\}\}`)
	sectionRE      = regexp.MustCompile(`^\[([^\]]+)\]$`)
	sensitiveRE    = regexp.MustCompile(`(?i)(token|secret|password|apikey|api_key|cookie|auth)`)
)

// splitTopLevelComma splits s on commas that are not inside quotes or braces.
// Returns malformed=true if quotes or braces remain unclosed at the end.
func splitTopLevelComma(s string) ([]string, bool) {
	var parts []string
	var cur strings.Builder
	var quote rune
	escaped := false
	braceDepth := 0
	malformed := false
	atTokenStart := true
	for _, r := range s {
		if quote != 0 {
			cur.WriteRune(r)
			if escaped {
				escaped = false
				continue
			}
			if r == '\\' {
				escaped = true
				continue
			}
			if r == quote {
				quote = 0
			}
			continue
		}
		if escaped {
			cur.WriteRune(r)
			escaped = false
			atTokenStart = false
			continue
		}
		switch {
		case r == '\\':
			escaped = true
			cur.WriteRune(r)
			atTokenStart = false
		case r == '"' || (r == '\'' && atTokenStart):
			quote = r
			cur.WriteRune(r)
			atTokenStart = false
		case r == '{':
			braceDepth++
			cur.WriteRune(r)
			atTokenStart = false
		case r == '}':
			if braceDepth == 0 {
				malformed = true
			} else {
				braceDepth--
			}
			cur.WriteRune(r)
			atTokenStart = false
		case r == ',' && braceDepth == 0:
			parts = append(parts, cur.String())
			cur.Reset()
			atTokenStart = true
		case r == ':' || r == '=':
			cur.WriteRune(r)
			atTokenStart = true
		case r == ' ' || r == '\t':
			cur.WriteRune(r)
		default:
			cur.WriteRune(r)
			atTokenStart = false
		}
	}
	if quote != 0 || braceDepth != 0 {
		malformed = true
	}
	parts = append(parts, cur.String())
	return parts, malformed
}

// splitRuleFields splits a [Rule] line on top-level commas, respecting (...), {...}, escapes, and quotes.
func splitRuleFields(s string) []string {
	var parts []string
	var cur strings.Builder
	var quote rune
	escaped := false
	parenDepth := 0
	braceDepth := 0
	atTokenStart := true
	for _, r := range s {
		if quote != 0 {
			cur.WriteRune(r)
			if escaped {
				escaped = false
				continue
			}
			if r == '\\' {
				escaped = true
				continue
			}
			if r == quote {
				quote = 0
			}
			continue
		}
		if escaped {
			cur.WriteRune(r)
			escaped = false
			atTokenStart = false
			continue
		}
		switch {
		case r == '\\':
			escaped = true
			cur.WriteRune(r)
			atTokenStart = false
		case r == '"' || (r == '\'' && atTokenStart):
			quote = r
			cur.WriteRune(r)
			atTokenStart = false
		case r == '(':
			parenDepth++
			cur.WriteRune(r)
			atTokenStart = false
		case r == ')':
			if parenDepth > 0 {
				parenDepth--
			}
			cur.WriteRune(r)
			atTokenStart = false
		case r == '{':
			braceDepth++
			cur.WriteRune(r)
			atTokenStart = false
		case r == '}':
			if braceDepth > 0 {
				braceDepth--
			}
			cur.WriteRune(r)
			atTokenStart = false
		case r == ',' && parenDepth == 0 && braceDepth == 0:
			parts = append(parts, cur.String())
			cur.Reset()
			atTokenStart = true
		case r == ' ' || r == '\t':
			cur.WriteRune(r)
		default:
			cur.WriteRune(r)
			atTokenStart = false
		}
	}
	parts = append(parts, cur.String())
	return parts
}

// Parse extracts metadata, argument declarations, placeholders, and sections.
func Parse(raw string) ParsedModule {
	parsed := ParsedModule{
		NormalizedRaw: Normalize(raw),
		ArgumentDefs:  []ArgumentDef{},
	}
	trimmedRaw := strings.TrimSpace(strings.TrimPrefix(parsed.NormalizedRaw, "\uFEFF"))
	if trimmedRaw == "" {
		parsed.UpstreamName = "未命名模块"
		return parsed
	}

	lines := strings.Split(parsed.NormalizedRaw, "\n")
	argOrder := make([]string, 0)
	argMap := make(map[string]ArgumentDef)
	placeholders := make([]PlaceholderRef, 0)
	invalid := make([]InvalidArgumentDecl, 0)
	sectionsSeen := make(map[string]bool)
	sections := make([]string, 0)
	currentSection := ""

	for idx, lineText := range lines {
		lineNumber := idx + 1
		trimmed := strings.TrimSpace(lineText)

		if strings.HasPrefix(trimmed, "#!") {
			directive := trimmed[2:]
			eq := strings.Index(directive, "=")
			if eq > 0 {
				key := strings.ToLower(strings.TrimSpace(directive[:eq]))
				value := directive[eq+1:]
				switch key {
				case "name":
					parsed.UpstreamName = strings.TrimSpace(value)
				case "desc":
					parsed.UpstreamDesc = strings.TrimSpace(value)
				case "arguments-desc":
					parsed.ArgumentsDesc = strings.TrimSpace(value)
				case "system":
					parsed.System = strings.TrimSpace(value)
					parsed.SystemLine = lineNumber
				case "requirement":
					parsed.Requirement = strings.TrimSpace(value)
					parsed.RequirementLine = lineNumber
				case "arguments":
					if strings.TrimSpace(value) == "" {
						continue
					}
					parts, malformed := splitTopLevelComma(value)
					invalidBefore := len(invalid)
					for _, part := range parts {
						entry := strings.TrimSpace(part)
						if entry == "" {
							invalid = append(invalid, InvalidArgumentDecl{Raw: "", Line: lineNumber})
							continue
						}
						colon := strings.Index(entry, ":")
						name := entry
						if colon >= 0 {
							name = entry[:colon]
						}
						name = strings.TrimSpace(name)
						if !argumentNameRE.MatchString(name) {
							invalid = append(invalid, InvalidArgumentDecl{Raw: entry, Line: lineNumber})
							continue
						}
						def := ArgumentDef{Name: name}
						if colon >= 0 {
							def.HasDefault = true
							defaultValue := unquoteDefaultValue(entry[colon+1:])
							def.DefaultValue = &defaultValue
						}
						if _, exists := argMap[name]; !exists {
							argOrder = append(argOrder, name)
						}
						argMap[name] = def
					}
					if malformed && len(invalid) == invalidBefore {
						invalid = append(invalid, InvalidArgumentDecl{Raw: strings.TrimSpace(value), Line: lineNumber})
					}
				}
			}
			continue
		}

		if match := sectionRE.FindStringSubmatch(trimmed); match != nil {
			currentSection = strings.TrimSpace(match[1])
			if !sectionsSeen[currentSection] {
				sectionsSeen[currentSection] = true
				sections = append(sections, currentSection)
			}
			continue
		}

		if isCommentLine(trimmed) {
			continue
		}
		for _, match := range placeholderRE.FindAllStringSubmatch(lineText, -1) {
			placeholders = append(placeholders, PlaceholderRef{
				Name:    match[1],
				Line:    lineNumber,
				Section: currentSection,
			})
		}
	}

	refsByArg := make(map[string][]int)
	for _, ref := range placeholders {
		refs := refsByArg[ref.Name]
		found := false
		for _, line := range refs {
			if line == ref.Line {
				found = true
				break
			}
		}
		if !found {
			refs = append(refs, ref.Line)
		}
		refsByArg[ref.Name] = refs
	}

	defs := make([]ArgumentDef, 0, len(argOrder))
	for _, name := range argOrder {
		def := argMap[name]
		refs := refsByArg[name]
		if refs == nil {
			refs = []int{}
		}
		def.ReferencedLines = refs
		def.Required = !def.HasDefault && len(refs) > 0
		def.SuggestedSensitive = sensitiveRE.MatchString(name)
		defs = append(defs, def)
	}

	parsed.ArgumentDefs = defs
	parsed.InvalidArgumentDecls = invalid
	parsed.Placeholders = placeholders
	parsed.SectionsPresent = sections
	if parsed.UpstreamName == "" {
		parsed.UpstreamName = "未命名模块"
	}
	return parsed
}

func unquoteDefaultValue(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if len(trimmed) < 2 {
		return raw
	}
	quote := trimmed[0]
	if (quote != '"' && quote != '\'') || trimmed[len(trimmed)-1] != quote {
		return raw
	}
	// Only unquote when the opening quote spans the entire value (does not close early).
	var out strings.Builder
	out.Grow(len(trimmed) - 2)
	escaped := false
	for i := 1; i < len(trimmed)-1; i++ {
		ch := trimmed[i]
		if escaped {
			if ch == quote || ch == '\\' {
				out.WriteByte(ch)
			} else {
				out.WriteByte('\\')
				out.WriteByte(ch)
			}
			escaped = false
			continue
		}
		if ch == '\\' {
			escaped = true
			continue
		}
		if ch == quote {
			return raw
		}
		out.WriteByte(ch)
	}
	if escaped {
		return raw
	}
	return out.String()
}

func isCommentLine(trimmed string) bool {
	return trimmed == "" || strings.HasPrefix(trimmed, "#") || strings.HasPrefix(trimmed, "//") || strings.HasPrefix(trimmed, ";")
}

// Render performs a single-pass literal replacement of declared {{{arg}}} placeholders.
func Render(raw string, values map[string]string) string {
	parsed := Parse(raw)
	declared := make(map[string]ArgumentDef, len(parsed.ArgumentDefs))
	for _, def := range parsed.ArgumentDefs {
		declared[def.Name] = def
	}
	lines := strings.Split(parsed.NormalizedRaw, "\n")
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "#!") || isCommentLine(trimmed) {
			continue
		}
		lines[i] = placeholderRE.ReplaceAllStringFunc(line, func(full string) string {
			match := placeholderRE.FindStringSubmatch(full)
			if len(match) != 2 {
				return full
			}
			def, ok := declared[match[1]]
			if !ok {
				return full
			}
			if val, exists := values[def.Name]; exists {
				return val
			}
			if def.HasDefault && def.DefaultValue != nil {
				return *def.DefaultValue
			}
			return full
		})
	}
	return strings.Join(lines, "\n")
}
