package surge

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
)

const (
	diagInvalidArgumentDecl = "INVALID_ARG_DECL"
	diagInvalidArgValue     = "INVALID_ARG_VALUE"
	diagUndeclaredArg       = "UNDECLARED_ARG"
	diagMissingRequiredArg  = "MISSING_REQUIRED_ARG"
	diagForbiddenSection    = "FORBIDDEN_SECTION"
	diagUnsupportedSection  = "UNSUPPORTED_SECTION"
	diagMITMForbiddenField  = "MITM_FORBIDDEN_FIELD"
	diagMITMMixedOperator   = "MITM_MIXED_OPERATOR"
	diagDuplicateScript     = "DUPLICATE_SCRIPT"
	diagHostConflict        = "HOST_CONFLICT"
	diagGeneralConflict     = "GENERAL_CONFLICT"
	diagUnknownPolicy       = "UNKNOWN_POLICY"
)

var supportedSectionOrder = []string{
	"General",
	"Rule",
	"URL Rewrite",
	"Header Rewrite",
	"Body Rewrite",
	"Map Local",
	"Host",
	"Script",
	"MITM",
}

var supportedSectionSet = map[string]bool{
	"General":        true,
	"Rule":           true,
	"URL Rewrite":    true,
	"Header Rewrite": true,
	"Body Rewrite":   true,
	"Map Local":      true,
	"Host":           true,
	"Script":         true,
	"MITM":           true,
}

var forbiddenSectionSet = map[string]bool{
	"Proxy":       true,
	"Proxy Group": true,
}

var forbiddenMITMKeys = map[string]bool{
	"ca-p12":        true,
	"ca-passphrase": true,
}

type scriptSeen struct {
	rhs           string
	instanceAlias string
	line          int
}

type hostSeen struct {
	value         string
	instanceAlias string
	line          int
}

type generalSeen struct {
	value         string
	instanceAlias string
	line          int
}

// Compile parses, substitutes arguments, merges, validates, and serializes a
// subscription's ordered module inputs deterministically.
func Compile(req CompileRequest) (CompileResult, error) {
	var diagnostics []Diagnostic
	var risks []Risk
	addDiag := func(d Diagnostic) { diagnostics = append(diagnostics, d) }

	buckets := make(map[string][]string, len(supportedSectionOrder))
	for _, sec := range supportedSectionOrder {
		buckets[sec] = []string{}
	}

	mitmAppendHosts := make([]string, 0)
	mitmAppendSet := make(map[string]bool)
	mitmOtherLines := make([]string, 0)
	mitmOtherSet := make(map[string]bool)
	sawMitmAppend := false
	sawMitmNonAppend := false

	seenScripts := make(map[string]scriptSeen)
	seenHosts := make(map[string]hostSeen)
	seenGeneral := make(map[string]generalSeen)

	activeMembers := 0

	for _, module := range req.Modules {
		if !module.Enabled {
			continue
		}
		activeMembers++
		parsed := Parse(string(module.Raw))
		declared := make(map[string]ArgumentDef, len(parsed.ArgumentDefs))
		for _, def := range parsed.ArgumentDefs {
			declared[def.Name] = def
		}

		for _, bad := range parsed.InvalidArgumentDecls {
			addDiag(Diagnostic{
				Code:          diagInvalidArgumentDecl,
				Severity:      SeverityError,
				InstanceID:    module.InstanceID,
				InstanceAlias: module.Alias,
				Section:       "Metadata",
				Line:          bad.Line,
				Message:       "参数名「" + bad.Raw + "」格式不对，只支持英文字母、数字和下划线。",
				Suggestion:    "等待模块作者修复，或联系作者确认参数名称。",
			})
		}

		effective := make(map[string]string)
		for _, def := range parsed.ArgumentDefs {
			if val, ok := module.Arguments[def.Name]; ok {
				effective[def.Name] = val
			} else if def.HasDefault && def.DefaultValue != nil {
				effective[def.Name] = *def.DefaultValue
			}
		}
		for name, val := range effective {
			if strings.ContainsAny(val, "\r\n\x00") {
				line := 1
				if def, ok := declared[name]; ok && len(def.ReferencedLines) > 0 {
					line = def.ReferencedLines[0]
				}
				addDiag(Diagnostic{
					Code:          diagInvalidArgValue,
					Severity:      SeverityError,
					InstanceID:    module.InstanceID,
					InstanceAlias: module.Alias,
					Section:       "Arguments",
					Line:          line,
					Message:       "参数「" + name + "」里包含换行或特殊控制字符，不能写入配置。",
					Suggestion:    "去掉多余的换行符后再重新保存。",
				})
			}
		}

		reportedMissing := make(map[string]bool)
		for _, ref := range parsed.Placeholders {
			def, declaredOK := declared[ref.Name]
			if !declaredOK {
				addDiag(Diagnostic{
					Code:          diagUndeclaredArg,
					Severity:      SeverityError,
					InstanceID:    module.InstanceID,
					InstanceAlias: module.Alias,
					Section:       defaultString(ref.Section, "Body"),
					Line:          ref.Line,
					Message:       "第 " + itoa(ref.Line) + " 行写成了 {{{" + ref.Name + "}}}，和模块声明的参数名对不上（注意区分大小写）。",
					Suggestion:    "检查拼写，或先暂时关闭此模块。",
				})
				continue
			}
			if _, ok := effective[ref.Name]; !ok && !reportedMissing[ref.Name] {
				reportedMissing[ref.Name] = true
				addDiag(Diagnostic{
					Code:          diagMissingRequiredArg,
					Severity:      SeverityError,
					InstanceID:    module.InstanceID,
					InstanceAlias: module.Alias,
					Section:       defaultString(ref.Section, "Body"),
					Line:          ref.Line,
					Message:       "必填参数「" + ref.Name + "」还没有填写，且模块没有提供默认值。",
					Suggestion:    "补上 " + ref.Name + "，不需要值时可留空。",
				})
			}
			_ = def
		}

		for _, sensName := range module.SensitiveArgs {
			val, ok := effective[sensName]
			if !ok || val == "" {
				continue
			}
			if def, exists := declared[sensName]; exists && len(def.ReferencedLines) > 0 {
				risks = append(risks, Risk{
					Code:          "SENSITIVE_ARG_IN_ARTIFACT",
					InstanceID:    module.InstanceID,
					InstanceAlias: module.Alias,
					ArgName:       sensName,
					Message:       "含密钥类参数：" + module.Alias + " · " + sensName,
					Detail:        "这个参数会明文写进订阅文件里，请勿把订阅链接发给他人。",
				})
			}
		}

		rendered := Render(string(module.Raw), effective)
		renderedLines := strings.Split(rendered, "\n")
		currentSection := ""
		for idx, rawLine := range renderedLines {
			lineNum := idx + 1
			trimmed := strings.TrimSpace(rawLine)
			if strings.HasPrefix(trimmed, "#!") || isCommentLine(trimmed) {
				continue
			}
			if match := sectionRE.FindStringSubmatch(trimmed); match != nil {
				currentSection = strings.TrimSpace(match[1])
				if forbiddenSectionSet[currentSection] {
					addDiag(Diagnostic{
						Code:          diagForbiddenSection,
						Severity:      SeverityError,
						InstanceID:    module.InstanceID,
						InstanceAlias: module.Alias,
						Section:       currentSection,
						Line:          lineNum,
						Message:       "模块里包含了不允许合并的 [" + currentSection + "] 节点。",
						Suggestion:    "订阅模块不能自带代理或策略组，请先关闭或移出该模块。",
					})
				} else if !supportedSectionSet[currentSection] {
					addDiag(Diagnostic{
						Code:          diagUnsupportedSection,
						Severity:      SeverityError,
						InstanceID:    module.InstanceID,
						InstanceAlias: module.Alias,
						Section:       currentSection,
						Line:          lineNum,
						Message:       "暂不支持合并 [" + currentSection + "] 节点。",
						Suggestion:    "目前支持常规规则、重写、Map Local、脚本、Host、MITM 和 General 配置。",
					})
				}
				continue
			}
			if currentSection == "" || forbiddenSectionSet[currentSection] || !supportedSectionSet[currentSection] {
				continue
			}

			switch currentSection {
			case "Rule":
				if policy := extractRulePolicy(trimmed); policy != "" && len(req.KnownPolicies) > 0 && !containsString(req.KnownPolicies, policy) {
					addDiag(Diagnostic{
						Code:          diagUnknownPolicy,
						Severity:      SeverityWarning,
						InstanceID:    module.InstanceID,
						InstanceAlias: module.Alias,
						Section:       "Rule",
						Line:          lineNum,
						Message:       "规则用到的策略「" + policy + "」不在你的常用策略清单里。",
						Suggestion:    "如果 Surge 主配置里已有这个策略可忽略此提醒，也可以更新常用策略名清单。",
					})
				}
				buckets["Rule"] = append(buckets["Rule"], trimmed)
			case "Script":
				eq := strings.Index(trimmed, "=")
				if eq > 0 {
					scriptName := strings.TrimSpace(trimmed[:eq])
					rhs := strings.TrimSpace(trimmed[eq+1:])
					prev, exists := seenScripts[scriptName]
					if exists && prev.rhs != rhs {
						addDiag(Diagnostic{
							Code:          diagDuplicateScript,
							Severity:      SeverityError,
							InstanceID:    module.InstanceID,
							InstanceAlias: module.Alias,
							Section:       "Script",
							Line:          lineNum,
							Message:       "脚本「" + scriptName + "」在两个模块里都有定义且内容不同，为防互相覆盖已暂停发布。",
							Related:       []string{"和「" + prev.instanceAlias + "」第 " + itoa(prev.line) + " 行同名冲突"},
							Suggestion:    "去「包含的模块」里暂时关闭其中一个模块即可。",
						})
					} else if !exists {
						seenScripts[scriptName] = scriptSeen{rhs: rhs, instanceAlias: module.Alias, line: lineNum}
						buckets["Script"] = append(buckets["Script"], trimmed)
					}
				} else {
					buckets["Script"] = append(buckets["Script"], trimmed)
				}
			case "Host":
				eq := strings.Index(trimmed, "=")
				if eq > 0 {
					key := strings.TrimSpace(trimmed[:eq])
					val := strings.TrimSpace(trimmed[eq+1:])
					prev, exists := seenHosts[key]
					if exists && prev.value != val {
						addDiag(Diagnostic{
							Code:          diagHostConflict,
							Severity:      SeverityError,
							InstanceID:    module.InstanceID,
							InstanceAlias: module.Alias,
							Section:       "Host",
							Line:          lineNum,
							Message:       "域名「" + key + "」在两个模块里指向了不同的 IP/目标：" + prev.value + " 与 " + val + "。",
							Related:       []string{"和「" + prev.instanceAlias + "」第 " + itoa(prev.line) + " 行指向不一致"},
							Suggestion:    "关闭其中冲突的模块即可继续发布。",
						})
					} else if !exists {
						seenHosts[key] = hostSeen{value: val, instanceAlias: module.Alias, line: lineNum}
						buckets["Host"] = append(buckets["Host"], trimmed)
					}
				} else {
					buckets["Host"] = append(buckets["Host"], trimmed)
				}
			case "General":
				eq := strings.Index(trimmed, "=")
				if eq > 0 {
					key := strings.TrimSpace(trimmed[:eq])
					val := strings.TrimSpace(trimmed[eq+1:])
					prev, exists := seenGeneral[key]
					if exists && prev.value != val {
						addDiag(Diagnostic{
							Code:          diagGeneralConflict,
							Severity:      SeverityError,
							InstanceID:    module.InstanceID,
							InstanceAlias: module.Alias,
							Section:       "General",
							Line:          lineNum,
							Message:       "通用设置「" + key + "」在两个模块里写了不同值，无法自动合并。",
							Related:       []string{"和「" + prev.instanceAlias + "」第 " + itoa(prev.line) + " 行设置冲突"},
							Suggestion:    "关闭其中冲突的模块即可继续发布。",
						})
					} else if !exists {
						seenGeneral[key] = generalSeen{value: val, instanceAlias: module.Alias, line: lineNum}
						buckets["General"] = append(buckets["General"], trimmed)
					}
				} else {
					buckets["General"] = append(buckets["General"], trimmed)
				}
			case "MITM":
				eq := strings.Index(trimmed, "=")
				if eq <= 0 {
					continue
				}
				key := strings.ToLower(strings.TrimSpace(trimmed[:eq]))
				rhs := strings.TrimSpace(trimmed[eq+1:])
				if forbiddenMITMKeys[key] {
					addDiag(Diagnostic{
						Code:          diagMITMForbiddenField,
						Severity:      SeverityError,
						InstanceID:    module.InstanceID,
						InstanceAlias: module.Alias,
						Section:       "MITM",
						Line:          lineNum,
						Message:       "模块不允许修改 HTTPS 根证书字段「" + key + "」。",
						Suggestion:    "根证书请在手机 Surge 本机设置中管理，请关闭或移出该模块。",
					})
					continue
				}
				if key == "hostname" {
					if strings.HasPrefix(rhs, "%APPEND%") {
						sawMitmAppend = true
						list := strings.TrimSpace(rhs[len("%APPEND%"):])
						for _, item := range strings.Split(list, ",") {
							host := strings.TrimSpace(item)
							if host != "" && !mitmAppendSet[host] {
								mitmAppendSet[host] = true
								mitmAppendHosts = append(mitmAppendHosts, host)
							}
						}
					} else {
						sawMitmNonAppend = true
						if !mitmOtherSet[trimmed] {
							mitmOtherSet[trimmed] = true
							mitmOtherLines = append(mitmOtherLines, trimmed)
						}
					}
					if sawMitmAppend && sawMitmNonAppend {
						addDiag(Diagnostic{
							Code:          diagMITMMixedOperator,
							Severity:      SeverityError,
							InstanceID:    module.InstanceID,
							InstanceAlias: module.Alias,
							Section:       "MITM",
							Line:          lineNum,
							Message:       "两个模块的 MITM 域名写法不兼容（一个追加、一个覆盖），无法安全合并。",
							Suggestion:    "暂时关闭其中使用非 %APPEND% 写法的模块即可。",
						})
					}
				} else if !mitmOtherSet[trimmed] {
					mitmOtherSet[trimmed] = true
					mitmOtherLines = append(mitmOtherLines, trimmed)
				}
			default:
				buckets[currentSection] = append(buckets[currentSection], trimmed)
			}
		}
	}

	if len(mitmAppendHosts) > 0 {
		buckets["MITM"] = append(buckets["MITM"], "hostname = %APPEND% "+strings.Join(mitmAppendHosts, ", "))
	}
	for _, extra := range mitmOtherLines {
		if !containsString(buckets["MITM"], extra) {
			buckets["MITM"] = append(buckets["MITM"], extra)
		}
	}

	outBlocks := []string{"#!name=" + req.SubscriptionName}
	for _, sec := range supportedSectionOrder {
		entries := buckets[sec]
		if len(entries) == 0 {
			continue
		}
		outBlocks = append(outBlocks, "", "["+sec+"]")
		outBlocks = append(outBlocks, entries...)
	}
	output := []byte(strings.Join(outBlocks, "\n") + "\n")

	if len(outBlocks) == 1 || activeMembers == 0 {
		risks = append(risks, Risk{
			Code:    "EMPTY_MODULE",
			Message: "当前订阅为空（没有任何启用的规则）",
			Detail:  "清空发布前，建议确认你的 Surge 版本支持空模块，或先在手机 Surge 里关闭这个聚合模块。",
		})
	}

	sum := sha256.Sum256(output)
	return CompileResult{
		Output:      output,
		SHA256:      hex.EncodeToString(sum[:]),
		Diagnostics: diagnostics,
		Risks:       risks,
	}, nil
}

func extractRulePolicy(line string) string {
	if idx := strings.Index(line, "//"); idx >= 0 {
		line = line[:idx]
	}
	line = strings.TrimSpace(line)
	if line == "" {
		return ""
	}
	parts := strings.Split(line, ",")
	for i := range parts {
		parts[i] = strings.TrimSpace(parts[i])
	}
	if strings.EqualFold(parts[0], "FINAL") {
		if len(parts) >= 2 {
			return parts[1]
		}
		return ""
	}
	if len(parts) >= 3 {
		return parts[2]
	}
	return ""
}

func containsString(list []string, target string) bool {
	for _, item := range list {
		if item == target {
			return true
		}
	}
	return false
}

func defaultString(value, fallback string) string {
	if value == "" {
		return fallback
	}
	return value
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	negative := n < 0
	if negative {
		n = -n
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if negative {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}
