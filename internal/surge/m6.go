package surge

import (
	"regexp"
	"strings"
)

// parseSSIDSetting extracts the leading SSID key (handling double-quoted SSIDs
// that contain spaces) and the trailing setting expression.
func parseSSIDSetting(line string) (ssid string, setting string) {
	trimmed := strings.TrimSpace(line)
	if trimmed == "" {
		return "", ""
	}
	if trimmed[0] == '"' || trimmed[0] == '\'' {
		q := trimmed[0]
		escaped := false
		for i := 1; i < len(trimmed); i++ {
			if escaped {
				escaped = false
				continue
			}
			if trimmed[i] == '\\' {
				escaped = true
				continue
			}
			if trimmed[i] == q {
				return trimmed[1:i], strings.TrimSpace(trimmed[i+1:])
			}
		}
		return "", ""
	}
	idx := strings.IndexAny(trimmed, " \t")
	if idx < 0 {
		return trimmed, ""
	}
	return trimmed[:idx], strings.TrimSpace(trimmed[idx+1:])
}

// replaceAttributeValue replaces the value of attrKey (e.g. script-path) inside
// a comma-separated Surge attribute RHS while preserving quoting style.
func replaceAttributeValue(rhs, attrKey, newValue string) string {
	fields, _ := splitTopLevelComma(rhs)
	modified := false
	for i, field := range fields {
		trimmedField := strings.TrimSpace(field)
		eq := strings.Index(trimmedField, "=")
		if eq <= 0 {
			continue
		}
		k := strings.TrimSpace(trimmedField[:eq])
		if !strings.EqualFold(k, attrKey) {
			continue
		}
		v := strings.TrimSpace(trimmedField[eq+1:])
		_, quote := unquoteWithChar(v)
		replacement := newValue
		if quote != 0 {
			replacement = string(quote) + newValue + string(quote)
		}
		fields[i] = k + "=" + replacement
		modified = true
	}
	if !modified {
		return rhs
	}
	out := make([]string, len(fields))
	for i, field := range fields {
		out[i] = strings.TrimSpace(field)
	}
	return strings.Join(out, ", ")
}

// ValidateOverrideRule validates a single subscription-local override rule.
// It returns a diagnostic code and error message if invalid.
func ValidateOverrideRule(ov OverrideRule) (code, msg string) {
	sec := strings.TrimSpace(ov.Section)
	if forbiddenSectionSet[sec] {
		return diagOverrideForbidden, "本地覆写不允许操作 [" + sec + "] 节点。"
	}
	if !supportedSectionSet[sec] {
		return diagOverrideInvalid, "本地覆写不支持目标节点「" + sec + "」。"
	}
	action := strings.TrimSpace(ov.Action)
	if action != "append" && action != "remove" && action != "replace" {
		return diagOverrideInvalid, "本地覆写动作必须为 append、remove 或 replace。"
	}
	if action == "append" || (action == "replace" && ov.MatchType == "exact") {
		if code, msg := validateOverrideLine(sec, ov.Value, action == "append"); code != "" {
			return code, msg
		}
	} else if action == "replace" {
		if strings.ContainsAny(ov.Value, "\r\n\x00") {
			return diagOverrideInvalid, "本地覆写值不能包含换行或 NUL 控制字符。"
		}
	}
	if action == "remove" || action == "replace" {
		if strings.TrimSpace(ov.Match) == "" {
			return diagOverrideInvalid, "remove/replace 覆写规则必须填写匹配条件。"
		}
		switch ov.MatchType {
		case "exact", "contains":
		case "regex":
			if _, err := regexp.Compile(ov.Match); err != nil {
				return diagOverrideInvalid, "正则表达式无效：" + err.Error()
			}
		default:
			return diagOverrideInvalid, "匹配类型必须为 exact、contains 或 regex。"
		}
	}
	return "", ""
}

func validateOverrideLine(section, value string, requireNonEmpty bool) (code, msg string) {
	if requireNonEmpty && strings.TrimSpace(value) == "" {
		return diagOverrideInvalid, "append 覆写规则的值不能为空。"
	}
	if strings.ContainsAny(value, "\r\n\x00") {
		return diagOverrideInvalid, "本地覆写值不能包含换行或 NUL 控制字符。"
	}
	trimmed := strings.TrimSpace(value)
	if strings.HasPrefix(trimmed, "#!") || sectionRE.MatchString(trimmed) {
		return diagOverrideInvalid, "本地覆写值不能注入元数据指令或节点标题。"
	}
	if section == "MITM" {
		if eq := strings.Index(trimmed, "="); eq > 0 {
			key := strings.ToLower(strings.TrimSpace(trimmed[:eq]))
			if forbiddenMITMKeys[key] {
				return diagOverrideForbidden, "本地覆写不允许修改根证书字段「" + key + "」。"
			}
		}
	}
	return "", ""
}

func applyOverrides(
	overrides []OverrideRule,
	buckets map[string][]bucketEntry,
	diagnostics *[]Diagnostic,
	onCertDisabled func(alias, id string),
) []OverrideHit {
	if len(overrides) == 0 {
		return nil
	}
	hits := make([]OverrideHit, 0, len(overrides))
	for _, ov := range overrides {
		if !ov.Enabled {
			continue
		}
		if code, msg := ValidateOverrideRule(ov); code != "" {
			*diagnostics = append(*diagnostics, Diagnostic{
				Code:       code,
				Severity:   SeverityError,
				Section:    ov.Section,
				Message:    msg,
				Suggestion: "请修正或停用该本地覆写规则后重新预览。",
			})
			continue
		}

		sec := strings.TrimSpace(ov.Section)
		action := strings.TrimSpace(ov.Action)
		hit := OverrideHit{
			OverrideID: ov.ID,
			Comment:    ov.Comment,
			Section:    sec,
			Action:     action,
		}

		switch action {
		case "remove":
			var compiledRE *regexp.Regexp
			if ov.MatchType == "regex" {
				compiledRE, _ = regexp.Compile(ov.Match)
			}
			kept := make([]bucketEntry, 0, len(buckets[sec]))
			for _, ent := range buckets[sec] {
				if overrideMatches(ent.text, ov.MatchType, ov.Match, compiledRE) {
					hit.Hits++
					continue
				}
				kept = append(kept, ent)
			}
			buckets[sec] = kept

		case "replace":
			var compiledRE *regexp.Regexp
			if ov.MatchType == "regex" {
				compiledRE, _ = regexp.Compile(ov.Match)
			}
			for i, ent := range buckets[sec] {
				if !overrideMatches(ent.text, ov.MatchType, ov.Match, compiledRE) {
					continue
				}
				var next string
				switch ov.MatchType {
				case "exact":
					next = strings.TrimSpace(ov.Value)
				case "contains":
					next = strings.ReplaceAll(ent.text, ov.Match, ov.Value)
				case "regex":
					next = compiledRE.ReplaceAllString(ent.text, ov.Value)
				}
				if code, msg := validateOverrideLine(sec, next, true); code != "" {
					*diagnostics = append(*diagnostics, Diagnostic{
						Code:       code,
						Severity:   SeverityError,
						Section:    sec,
						Message:    "本地覆写替换结果非法：" + msg,
						Suggestion: "请调整替换表达式后重新预览。",
					})
					continue
				}
				if (sec == "MITM" || sec == "General") && isCertVerifyDisabledLine(next) && onCertDisabled != nil {
					onCertDisabled("本地覆写", "override:"+ov.ID)
				}
				buckets[sec][i].text = next
				hit.Hits++
			}

		case "append":
			val := strings.TrimSpace(ov.Value)
			if sec == "MITM" {
				merged, mixedErr := mergeMITMAppendOverride(buckets, val)
				if mixedErr != "" {
					*diagnostics = append(*diagnostics, Diagnostic{
						Code:       diagMITMMixedOperator,
						Severity:   SeverityError,
						Section:    sec,
						Message:    mixedErr,
						Suggestion: "请调整本地覆写的 hostname 操作符，避免与已有 MITM 配置混用。",
					})
					break
				}
				if merged {
					hit.Hits = 1
				} else {
					buckets[sec] = append(buckets[sec], bucketEntry{
						text:          val,
						instanceID:    "override:" + ov.ID,
						instanceAlias: "本地覆写",
						sourceLine:    0,
					})
					hit.Hits = 1
				}
			} else {
				buckets[sec] = append(buckets[sec], bucketEntry{
					text:          val,
					instanceID:    "override:" + ov.ID,
					instanceAlias: "本地覆写",
					sourceLine:    0,
				})
				hit.Hits = 1
			}
			if (sec == "MITM" || sec == "General") && isCertVerifyDisabledLine(val) && onCertDisabled != nil {
				onCertDisabled("本地覆写", "override:"+ov.ID)
			}
		}

		hits = append(hits, hit)
	}
	return hits
}

func overrideMatches(line, matchType, match string, re *regexp.Regexp) bool {
	switch matchType {
	case "exact":
		return strings.TrimSpace(line) == strings.TrimSpace(match)
	case "contains":
		return strings.Contains(line, match)
	case "regex":
		return re != nil && re.MatchString(line)
	default:
		return false
	}
}

func mergeMITMAppendOverride(buckets map[string][]bucketEntry, val string) (merged bool, mixedErr string) {
	eq := strings.Index(val, "=")
	if eq <= 0 {
		return false, ""
	}
	key := strings.ToLower(strings.TrimSpace(val[:eq]))
	rhs := strings.TrimSpace(val[eq+1:])
	if key != "hostname" {
		return false, ""
	}
	valOp := mitmHostnameOp(rhs)
	for i, ent := range buckets["MITM"] {
		eeq := strings.Index(ent.text, "=")
		if eeq <= 0 {
			continue
		}
		ekey := strings.ToLower(strings.TrimSpace(ent.text[:eeq]))
		erhs := strings.TrimSpace(ent.text[eeq+1:])
		if ekey != "hostname" {
			continue
		}
		existOp := mitmHostnameOp(erhs)
		if existOp != valOp {
			return false, "本地覆写的 MITM hostname 操作符与现有模块配置不兼容（%APPEND%、%INSERT% 或覆写混用）。"
		}
		if valOp != "append" && valOp != "insert" {
			return false, "本地覆写的 MITM hostname 覆写与现有模块配置冲突。"
		}
		prefix := "%APPEND%"
		if valOp == "insert" {
			prefix = "%INSERT%"
		}
		existingRaw := strings.TrimSpace(erhs[len(prefix):])
		hosts := make([]string, 0)
		seen := make(map[string]bool)
		for _, item := range strings.Split(existingRaw, ",") {
			h := strings.TrimSpace(item)
			if h != "" && !seen[h] {
				seen[h] = true
				hosts = append(hosts, h)
			}
		}
		addedRaw := strings.TrimSpace(rhs[len(prefix):])
		for _, item := range strings.Split(addedRaw, ",") {
			h := strings.TrimSpace(item)
			if h != "" && !seen[h] {
				seen[h] = true
				hosts = append(hosts, h)
			}
		}
		buckets["MITM"][i].text = "hostname = " + prefix + " " + strings.Join(hosts, ", ")
		return true, ""
	}
	return false, ""
}

func mitmHostnameOp(rhs string) string {
	upper := strings.ToUpper(strings.TrimSpace(rhs))
	switch {
	case strings.HasPrefix(upper, "%APPEND%"):
		return "append"
	case strings.HasPrefix(upper, "%INSERT%"):
		return "insert"
	default:
		return "override"
	}
}

func isCertVerifyDisabledLine(line string) bool {
	eq := strings.Index(line, "=")
	if eq <= 0 {
		return false
	}
	key := strings.ToLower(strings.TrimSpace(line[:eq]))
	val := strings.TrimSpace(line[eq+1:])
	return key == "skip-server-cert-verify" && isTruthyValue(val)
}

// ExtractScriptRefs returns all external HTTPS script references across enabled
// module inputs after applying argument substitution and relative-path resolution.
func ExtractScriptRefs(modules []ModuleInput) []ScriptRef {
	refs := make([]ScriptRef, 0)
	seen := make(map[string]bool)
	for _, module := range modules {
		if !module.Enabled {
			continue
		}
		parsed := Parse(string(module.Raw))
		effective := make(map[string]string, len(parsed.ArgumentDefs))
		for _, def := range parsed.ArgumentDefs {
			if val, ok := module.Arguments[def.Name]; ok {
				effective[def.Name] = val
			} else if def.HasDefault && def.DefaultValue != nil {
				effective[def.Name] = *def.DefaultValue
			}
		}
		rendered := Render(string(module.Raw), effective)
		currentSection := ""
		for idx, rawLine := range strings.Split(rendered, "\n") {
			trimmed := strings.TrimSpace(rawLine)
			if strings.HasPrefix(trimmed, "#!") || isCommentLine(trimmed) {
				continue
			}
			if match := sectionRE.FindStringSubmatch(trimmed); match != nil {
				currentSection = strings.TrimSpace(match[1])
				continue
			}
			if currentSection != "Script" {
				continue
			}
			eq := strings.Index(trimmed, "=")
			if eq <= 0 {
				continue
			}
			scriptName := strings.TrimSpace(trimmed[:eq])
			rhs := strings.TrimSpace(stripInlineComment(trimmed[eq+1:]))
			_, meta, unresolved := processAttributeLine(rhs, "script-path", module.SourceURL)
			if unresolved || !strings.HasPrefix(strings.ToLower(meta.path), "https://") {
				continue
			}
			key := scriptName + "\x00" + meta.path
			if seen[key] {
				continue
			}
			seen[key] = true
			refs = append(refs, ScriptRef{
				ScriptName:    scriptName,
				URL:           meta.path,
				InstanceID:    module.InstanceID,
				InstanceAlias: module.Alias,
				Line:          idx + 1,
			})
		}
	}
	return refs
}
