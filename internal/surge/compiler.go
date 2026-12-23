package surge

import (
	"crypto/sha256"
	"encoding/hex"
	"net/url"
	"strings"
)

const (
	diagInvalidArgumentDecl    = "INVALID_ARG_DECL"
	diagInvalidArgValue        = "INVALID_ARG_VALUE"
	diagUndeclaredArg          = "UNDECLARED_ARG"
	diagMissingRequiredArg     = "MISSING_REQUIRED_ARG"
	diagUnsupportedSystem      = "UNSUPPORTED_SYSTEM"
	diagSystemUnknown          = "SYSTEM_UNKNOWN"
	diagSystemIncompatible     = "SYSTEM_INCOMPATIBLE"
	diagUnsupportedRequirement = "UNSUPPORTED_REQUIREMENT"
	diagRequirementUnmet       = "REQUIREMENT_UNMET"
	diagRenderStructureInvalid = "RENDER_STRUCTURE_INVALID"
	diagForbiddenSection       = "FORBIDDEN_SECTION"
	diagUnsupportedSection     = "UNSUPPORTED_SECTION"
	diagMITMForbiddenField     = "MITM_FORBIDDEN_FIELD"
	diagMITMUnsupportedField   = "MITM_UNSUPPORTED_FIELD"
	diagMITMMixedOperator      = "MITM_MIXED_OPERATOR"
	diagMITMConflict           = "MITM_CONFLICT"
	diagInvalidSubName         = "INVALID_SUBSCRIPTION_NAME"
	diagDuplicateScript        = "DUPLICATE_SCRIPT"
	diagDuplicateScriptExec    = "DUPLICATE_SCRIPT_EXECUTION"
	diagRelativePathUnresolved = "RELATIVE_PATH_UNRESOLVED"
	diagHostConflict           = "HOST_CONFLICT"
	diagGeneralConflict        = "GENERAL_CONFLICT"
	diagPanelConflict          = "PANEL_CONFLICT"
	diagSSIDSettingConflict    = "SSID_SETTING_CONFLICT"
	diagOverrideForbidden      = "OVERRIDE_FORBIDDEN"
	diagOverrideInvalid        = "OVERRIDE_INVALID"
	diagUnknownPolicy          = "UNKNOWN_POLICY"
	diagPolicyListUnverified   = "POLICY_LIST_UNVERIFIED"
	diagMatchOverlap           = "MATCH_OVERLAP"
	diagResidualPlaceholder    = "RESIDUAL_PLACEHOLDER"
	diagOutputTooLarge         = "OUTPUT_TOO_LARGE"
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
	"Panel",
	"SSID Setting",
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
	"Panel":          true,
	"SSID Setting":   true,
}

var forbiddenSectionSet = map[string]bool{
	"Proxy":       true,
	"Proxy Group": true,
}

var forbiddenMITMKeys = map[string]bool{
	"ca-p12":        true,
	"ca-passphrase": true,
}

var allowedMITMKeys = map[string]bool{
	"hostname":                true,
	"h2":                      true,
	"tcp-connection":          true,
	"skip-server-cert-verify": true,
	"alpn":                    true,
	"force-sni":               true,
	"enable":                  true,
}

type bucketEntry struct {
	text          string
	instanceID    string
	instanceAlias string
	sourceLine    int
}

type scriptSeen struct {
	rhs           string
	instanceAlias string
	line          int
}

type scriptExecSeen struct {
	name          string
	scriptType    string
	pattern       string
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

type matchSeen struct {
	instanceAlias string
	line          int
}

type mitmAttr struct {
	instanceID    string
	instanceAlias string
	sourceLine    int
}

// Compile parses, substitutes arguments, merges, validates, and serializes a
// subscription's ordered module inputs deterministically.
func Compile(req CompileRequest) (CompileResult, error) {
	var diagnostics []Diagnostic
	var risks []Risk
	addDiag := func(d Diagnostic) { diagnostics = append(diagnostics, d) }

	buckets := make(map[string][]bucketEntry, len(supportedSectionOrder))
	for _, sec := range supportedSectionOrder {
		buckets[sec] = []bucketEntry{}
	}

	mitmAppendHosts := make([]string, 0)
	mitmAppendSet := make(map[string]bool)
	var firstMITMAppend mitmAttr
	hasFirstMITMAppend := false

	mitmInsertHosts := make([]string, 0)
	mitmInsertSet := make(map[string]bool)
	var firstMITMInsert mitmAttr
	hasFirstMITMInsert := false

	mitmOverrideRHS := ""
	hasMITMOverride := false
	mitmOtherLines := make([]bucketEntry, 0)
	mitmOtherSet := make(map[string]bool)

	sawMitmAppend := false
	sawMitmInsert := false
	sawMitmOverride := false
	reportedMITMMixed := false

	seenScripts := make(map[string]scriptSeen)
	seenScriptPaths := make(map[string][]scriptExecSeen)
	seenHosts := make(map[string]hostSeen)
	seenGeneral := make(map[string]generalSeen)
	seenGeneralLists := make(map[string]*generalListState)
	seenMITMKeys := make(map[string]generalSeen)
	seenPanels := make(map[string]generalSeen)
	seenSSIDs := make(map[string]generalSeen)
	seenMatches := make(map[string]matchSeen)

	sawRuleWithPolicy := false
	subName := req.SubscriptionName
	if strings.ContainsAny(subName, "\r\n\x00") {
		addDiag(Diagnostic{
			Code:       diagInvalidSubName,
			Severity:   SeverityError,
			Section:    "Metadata",
			Line:       1,
			Message:    "订阅名称包含换行或 NUL 控制字符，已阻止编译。",
			Suggestion: "请去掉订阅名称中的换行符或控制字符。",
		})
		subName = strings.NewReplacer("\r", " ", "\n", " ", "\x00", "").Replace(subName)
	}

	activeMembers := 0

	for _, module := range req.Modules {
		if !module.Enabled {
			continue
		}
		activeMembers++
		parsed := Parse(string(module.Raw))
		for _, d := range evalSystem(parsed.System, req.Platform, module, parsed.SystemLine) {
			addDiag(d)
		}
		for _, d := range evalRequirement(parsed.Requirement, req.Platform, req.CoreVersion, module, parsed.RequirementLine) {
			addDiag(d)
		}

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
				Message:       "参数声明「" + bad.Raw + "」格式不对，参数名不能为空且不能包含花括号、引号、等号或控制字符，且不能有未闭合的引号或花括号。",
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

		origLines := strings.Split(parsed.NormalizedRaw, "\n")
		rendered := Render(string(module.Raw), effective)
		renderedLines := strings.Split(rendered, "\n")
		if len(origLines) != len(renderedLines) {
			addDiag(Diagnostic{
				Code:          diagRenderStructureInvalid,
				Severity:      SeverityError,
				InstanceID:    module.InstanceID,
				InstanceAlias: module.Alias,
				Section:       "Arguments",
				Line:          1,
				Message:       "参数替换后改变了模块行数结构，已阻止合并。",
				Suggestion:    "检查参数值中是否包含换行或异常控制字符。",
			})
			continue
		}

		currentSection := ""
		for idx, rawLine := range renderedLines {
			lineNum := idx + 1
			origTrimmed := strings.TrimSpace(origLines[idx])
			trimmed := strings.TrimSpace(rawLine)

			origWasDirective := strings.HasPrefix(origTrimmed, "#!")
			origWasSection := sectionRE.MatchString(origTrimmed)
			if !origWasDirective && !origWasSection && !isCommentLine(origTrimmed) {
				if strings.HasPrefix(trimmed, "#!") || sectionRE.MatchString(trimmed) {
					addDiag(Diagnostic{
						Code:          diagRenderStructureInvalid,
						Severity:      SeverityError,
						InstanceID:    module.InstanceID,
						InstanceAlias: module.Alias,
						Section:       defaultString(currentSection, "Body"),
						Line:          lineNum,
						Message:       "参数替换后该行变成了配置段标题或元数据指令，已阻止合并。",
						Suggestion:    "请修正对应参数值，避免突破原有行结构。",
					})
					continue
				}
			}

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

			entry := func(text string) bucketEntry {
				return bucketEntry{
					text:          text,
					instanceID:    module.InstanceID,
					instanceAlias: module.Alias,
					sourceLine:    lineNum,
				}
			}

			switch currentSection {
			case "Rule":
				if policy := extractRulePolicy(trimmed); policy != "" {
					sawRuleWithPolicy = true
					if len(req.KnownPolicies) > 0 && !containsString(req.KnownPolicies, policy) {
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
				}
				if matchKey := ruleMatchKey(trimmed); matchKey != "" {
					if prev, exists := seenMatches[matchKey]; exists {
						addDiag(Diagnostic{
							Code:          diagMatchOverlap,
							Severity:      SeverityWarning,
							InstanceID:    module.InstanceID,
							InstanceAlias: module.Alias,
							Section:       "Rule",
							Line:          lineNum,
							Message:       "规则匹配条件与前文重复，前面的规则会优先命中。",
							Related:       []string{"和「" + prev.instanceAlias + "」第 " + itoa(prev.line) + " 行匹配重叠"},
							Suggestion:    "确认顺序是否符合预期，或禁用重复的模块规则。",
						})
					} else {
						seenMatches[matchKey] = matchSeen{instanceAlias: module.Alias, line: lineNum}
					}
				}
				buckets["Rule"] = append(buckets["Rule"], entry(trimmed))
			case "Script":
				eq := strings.Index(trimmed, "=")
				if eq > 0 {
					scriptName := strings.TrimSpace(trimmed[:eq])
					rhs := strings.TrimSpace(stripInlineComment(trimmed[eq+1:]))
					normRHS := normalizeCommaSpacing(rhs)
					resolvedRHS, meta, unresolved := processAttributeLine(rhs, "script-path", module.SourceURL)
					normResolved := normalizeCommaSpacing(resolvedRHS)
					if unresolved {
						addDiag(Diagnostic{
							Code:          diagRelativePathUnresolved,
							Severity:      SeverityError,
							InstanceID:    module.InstanceID,
							InstanceAlias: module.Alias,
							Section:       "Script",
							Line:          lineNum,
							Message:       "脚本「" + scriptName + "」使用相对路径且无法解析为安全的 HTTPS 地址。",
							Suggestion:    "请将 script-path 改为完整的 https:// 地址，或从有效 HTTPS 来源导入。",
						})
					}
					if !unresolved && len(req.LockedScripts) > 0 {
						if pinned, ok := req.LockedScripts[meta.path]; ok && pinned != "" {
							resolvedRHS = replaceAttributeValue(resolvedRHS, "script-path", pinned)
							normResolved = normalizeCommaSpacing(resolvedRHS)
							meta.path = pinned
						}
					}
					finalLine := scriptName + " = " + resolvedRHS
					if !strings.Contains(trimmed, " = ") {
						finalLine = trimmed[:eq+1] + strings.TrimLeft(trimmed[eq+1:], " \t")
						if resolvedRHS != rhs {
							finalLine = scriptName + " = " + resolvedRHS
						} else {
							finalLine = trimmed
						}
					} else if resolvedRHS == rhs {
						finalLine = trimmed
					}
					_ = normRHS
					prev, exists := seenScripts[scriptName]
					if exists && prev.rhs != normResolved {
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
						seenScripts[scriptName] = scriptSeen{rhs: normResolved, instanceAlias: module.Alias, line: lineNum}
						if meta.path != "" && !unresolved {
							for _, other := range seenScriptPaths[meta.path] {
								if other.name != scriptName && scriptExecOverlaps(other, meta) {
									addDiag(Diagnostic{
										Code:          diagDuplicateScriptExec,
										Severity:      SeverityWarning,
										InstanceID:    module.InstanceID,
										InstanceAlias: module.Alias,
										Section:       "Script",
										Line:          lineNum,
										Message:       "脚本「" + scriptName + "」与「" + other.name + "」引用了同一脚本地址，可能导致重复执行。",
										Related:       []string{"和「" + other.instanceAlias + "」第 " + itoa(other.line) + " 行脚本路径相同"},
										Suggestion:    "请确认是否需要同时保留两个脚本条目。",
									})
									break
								}
							}
							seenScriptPaths[meta.path] = append(seenScriptPaths[meta.path], scriptExecSeen{
								name:          scriptName,
								scriptType:    meta.scriptType,
								pattern:       meta.pattern,
								instanceAlias: module.Alias,
								line:          lineNum,
							})
						}
						buckets["Script"] = append(buckets["Script"], entry(finalLine))
					}
				} else {
					buckets["Script"] = append(buckets["Script"], entry(trimmed))
				}
			case "Map Local":
				resolvedLine, unresolved := processMapLocalLine(trimmed, module.SourceURL)
				if unresolved {
					addDiag(Diagnostic{
						Code:          diagRelativePathUnresolved,
						Severity:      SeverityError,
						InstanceID:    module.InstanceID,
						InstanceAlias: module.Alias,
						Section:       "Map Local",
						Line:          lineNum,
						Message:       "Map Local 条目使用相对 data-file 路径且无法解析为安全的 HTTPS 地址。",
						Suggestion:    "请将 data-file 改为完整的 https:// 地址，或从有效 HTTPS 来源导入。",
					})
				}
				if matchKey := patternMatchKey(currentSection, resolvedLine); matchKey != "" {
					if prev, exists := seenMatches[matchKey]; exists {
						addDiag(Diagnostic{
							Code:          diagMatchOverlap,
							Severity:      SeverityWarning,
							InstanceID:    module.InstanceID,
							InstanceAlias: module.Alias,
							Section:       currentSection,
							Line:          lineNum,
							Message:       "Map Local 匹配条件与前文重复，前面的规则会优先命中。",
							Related:       []string{"和「" + prev.instanceAlias + "」第 " + itoa(prev.line) + " 行匹配重叠"},
							Suggestion:    "确认顺序是否符合预期，或禁用重复模块。",
						})
					} else {
						seenMatches[matchKey] = matchSeen{instanceAlias: module.Alias, line: lineNum}
					}
				}
				buckets["Map Local"] = append(buckets["Map Local"], entry(resolvedLine))
			case "Host":
				eq := strings.Index(trimmed, "=")
				if eq > 0 {
					key := strings.TrimSpace(trimmed[:eq])
					normKey := strings.ToLower(key)
					val := strings.TrimSpace(trimmed[eq+1:])
					prev, exists := seenHosts[normKey]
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
						seenHosts[normKey] = hostSeen{value: val, instanceAlias: module.Alias, line: lineNum}
						buckets["Host"] = append(buckets["Host"], entry(trimmed))
					}
				} else {
					buckets["Host"] = append(buckets["Host"], entry(trimmed))
				}
			case "General":
				eq := strings.Index(trimmed, "=")
				if eq > 0 {
					key := strings.TrimSpace(trimmed[:eq])
					normKey := strings.ToLower(key)
					val := strings.TrimSpace(trimmed[eq+1:])
					op, rest := parseListOperator(val)
					if listState, hasList := seenGeneralLists[normKey]; hasList {
						if op == "scalar" || op != listState.op {
							addDiag(Diagnostic{
								Code:          diagGeneralConflict,
								Severity:      SeverityError,
								InstanceID:    module.InstanceID,
								InstanceAlias: module.Alias,
								Section:       "General",
								Line:          lineNum,
								Message:       "通用设置「" + key + "」在两个模块里使用了不兼容的操作符或值，无法自动合并。",
								Related:       []string{"和「" + listState.instanceAlias + "」第 " + itoa(listState.line) + " 行设置冲突"},
								Suggestion:    "关闭其中冲突的模块即可继续发布。",
							})
						} else {
							listState.appendItems(rest)
							prefix := "%APPEND%"
							if listState.op == "insert" {
								prefix = "%INSERT%"
							}
							buckets["General"][listState.bucketIdx].text = listState.rawKey + " = " + prefix + " " + strings.Join(listState.items, ", ")
						}
						continue
					}
					if prev, exists := seenGeneral[normKey]; exists {
						if op != "scalar" || prev.value != val {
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
						}
						continue
					}
					if op == "append" || op == "insert" {
						ls := &generalListState{
							rawKey:        key,
							op:            op,
							seen:          make(map[string]bool),
							bucketIdx:     len(buckets["General"]),
							instanceAlias: module.Alias,
							line:          lineNum,
						}
						ls.appendItems(rest)
						seenGeneralLists[normKey] = ls
						prefix := "%APPEND%"
						if op == "insert" {
							prefix = "%INSERT%"
						}
						buckets["General"] = append(buckets["General"], entry(key+" = "+prefix+" "+strings.Join(ls.items, ", ")))
					} else {
						seenGeneral[normKey] = generalSeen{value: val, instanceAlias: module.Alias, line: lineNum}
						buckets["General"] = append(buckets["General"], entry(trimmed))
					}
				} else {
					buckets["General"] = append(buckets["General"], entry(trimmed))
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
				if !allowedMITMKeys[key] {
					addDiag(Diagnostic{
						Code:          diagMITMUnsupportedField,
						Severity:      SeverityError,
						InstanceID:    module.InstanceID,
						InstanceAlias: module.Alias,
						Section:       "MITM",
						Line:          lineNum,
						Message:       "MITM 节点包含不支持的字段「" + key + "」。",
						Suggestion:    "请确认字段名称或暂时关闭此模块。",
					})
					continue
				}
				if key == "hostname" {
					upperRHS := strings.ToUpper(rhs)
					switch {
					case strings.HasPrefix(upperRHS, "%APPEND%"):
						sawMitmAppend = true
						if !hasFirstMITMAppend {
							hasFirstMITMAppend = true
							firstMITMAppend = mitmAttr{instanceID: module.InstanceID, instanceAlias: module.Alias, sourceLine: lineNum}
						}
						list := strings.TrimSpace(rhs[len("%APPEND%"):])
						for _, item := range strings.Split(list, ",") {
							host := strings.TrimSpace(item)
							if host != "" && !mitmAppendSet[host] {
								mitmAppendSet[host] = true
								mitmAppendHosts = append(mitmAppendHosts, host)
							}
						}
					case strings.HasPrefix(upperRHS, "%INSERT%"):
						sawMitmInsert = true
						if !hasFirstMITMInsert {
							hasFirstMITMInsert = true
							firstMITMInsert = mitmAttr{instanceID: module.InstanceID, instanceAlias: module.Alias, sourceLine: lineNum}
						}
						list := strings.TrimSpace(rhs[len("%INSERT%"):])
						for _, item := range strings.Split(list, ",") {
							host := strings.TrimSpace(item)
							if host != "" && !mitmInsertSet[host] {
								mitmInsertSet[host] = true
								mitmInsertHosts = append(mitmInsertHosts, host)
							}
						}
					default:
						sawMitmOverride = true
						if hasMITMOverride && mitmOverrideRHS != rhs {
							addDiag(Diagnostic{
								Code:          diagMITMMixedOperator,
								Severity:      SeverityError,
								InstanceID:    module.InstanceID,
								InstanceAlias: module.Alias,
								Section:       "MITM",
								Line:          lineNum,
								Message:       "两个模块的 MITM hostname 覆写值冲突，无法安全合并。",
								Suggestion:    "暂时关闭其中一个覆写 hostname 的模块即可。",
							})
							reportedMITMMixed = true
						} else if !hasMITMOverride {
							hasMITMOverride = true
							mitmOverrideRHS = rhs
							mitmOtherLines = append(mitmOtherLines, entry(trimmed))
						}
					}
					opKinds := 0
					if sawMitmAppend {
						opKinds++
					}
					if sawMitmInsert {
						opKinds++
					}
					if sawMitmOverride {
						opKinds++
					}
					if opKinds > 1 && !reportedMITMMixed {
						reportedMITMMixed = true
						addDiag(Diagnostic{
							Code:          diagMITMMixedOperator,
							Severity:      SeverityError,
							InstanceID:    module.InstanceID,
							InstanceAlias: module.Alias,
							Section:       "MITM",
							Line:          lineNum,
							Message:       "多个模块的 MITM 域名操作符不兼容（%APPEND%、%INSERT% 或覆写混用），无法安全合并。",
							Suggestion:    "暂时关闭其中使用不同操作符写法的模块即可。",
						})
					}
				} else {
					prev, exists := seenMITMKeys[key]
					if exists && !strings.EqualFold(prev.value, rhs) {
						addDiag(Diagnostic{
							Code:          diagMITMConflict,
							Severity:      SeverityError,
							InstanceID:    module.InstanceID,
							InstanceAlias: module.Alias,
							Section:       "MITM",
							Line:          lineNum,
							Message:       "MITM 设置「" + key + "」在两个模块里写了不同值（" + prev.value + " 与 " + rhs + "），无法自动合并。",
							Related:       []string{"和「" + prev.instanceAlias + "」第 " + itoa(prev.line) + " 行设置冲突"},
							Suggestion:    "关闭其中冲突的模块即可继续发布。",
						})
					} else if !exists {
						seenMITMKeys[key] = generalSeen{value: rhs, instanceAlias: module.Alias, line: lineNum}
						if !mitmOtherSet[key] {
							mitmOtherSet[key] = true
							mitmOtherLines = append(mitmOtherLines, entry(trimmed))
						}
					}
				}
			case "Panel":
				eq := strings.Index(trimmed, "=")
				if eq > 0 {
					key := strings.TrimSpace(trimmed[:eq])
					normKey := strings.ToLower(key)
					val := strings.TrimSpace(trimmed[eq+1:])
					prev, exists := seenPanels[normKey]
					if exists && prev.value != val {
						addDiag(Diagnostic{
							Code:          diagPanelConflict,
							Severity:      SeverityError,
							InstanceID:    module.InstanceID,
							InstanceAlias: module.Alias,
							Section:       "Panel",
							Line:          lineNum,
							Message:       "面板「" + key + "」在两个模块里定义不同，无法自动合并。",
							Related:       []string{"和「" + prev.instanceAlias + "」第 " + itoa(prev.line) + " 行定义冲突"},
							Suggestion:    "关闭其中冲突的模块即可继续发布。",
						})
					} else if !exists {
						seenPanels[normKey] = generalSeen{value: val, instanceAlias: module.Alias, line: lineNum}
						buckets["Panel"] = append(buckets["Panel"], entry(trimmed))
					}
				} else {
					buckets["Panel"] = append(buckets["Panel"], entry(trimmed))
				}
			case "SSID Setting":
				ssidKey, settingVal := parseSSIDSetting(trimmed)
				if ssidKey != "" {
					prev, exists := seenSSIDs[ssidKey]
					if exists && prev.value != settingVal {
						addDiag(Diagnostic{
							Code:          diagSSIDSettingConflict,
							Severity:      SeverityError,
							InstanceID:    module.InstanceID,
							InstanceAlias: module.Alias,
							Section:       "SSID Setting",
							Line:          lineNum,
							Message:       "SSID「" + ssidKey + "」在两个模块里配置不同，无法自动合并。",
							Related:       []string{"和「" + prev.instanceAlias + "」第 " + itoa(prev.line) + " 行配置冲突"},
							Suggestion:    "关闭其中冲突的模块即可继续发布。",
						})
					} else if !exists {
						seenSSIDs[ssidKey] = generalSeen{value: settingVal, instanceAlias: module.Alias, line: lineNum}
						buckets["SSID Setting"] = append(buckets["SSID Setting"], entry(trimmed))
					}
				} else {
					buckets["SSID Setting"] = append(buckets["SSID Setting"], entry(trimmed))
				}
			default:
				// URL Rewrite, Header Rewrite, Body Rewrite
				if matchKey := patternMatchKey(currentSection, trimmed); matchKey != "" {
					if prev, exists := seenMatches[matchKey]; exists {
						addDiag(Diagnostic{
							Code:          diagMatchOverlap,
							Severity:      SeverityWarning,
							InstanceID:    module.InstanceID,
							InstanceAlias: module.Alias,
							Section:       currentSection,
							Line:          lineNum,
							Message:       "重写规则匹配条件与前文重复，前面的规则会优先命中。",
							Related:       []string{"和「" + prev.instanceAlias + "」第 " + itoa(prev.line) + " 行匹配重叠"},
							Suggestion:    "确认顺序是否符合预期，或禁用重复模块。",
						})
					} else {
						seenMatches[matchKey] = matchSeen{instanceAlias: module.Alias, line: lineNum}
					}
				}
				buckets[currentSection] = append(buckets[currentSection], entry(trimmed))
			}
		}
	}

	if len(mitmAppendHosts) > 0 {
		buckets["MITM"] = append(buckets["MITM"], bucketEntry{
			text:          "hostname = %APPEND% " + strings.Join(mitmAppendHosts, ", "),
			instanceID:    firstMITMAppend.instanceID,
			instanceAlias: firstMITMAppend.instanceAlias,
			sourceLine:    firstMITMAppend.sourceLine,
		})
	}
	if len(mitmInsertHosts) > 0 {
		buckets["MITM"] = append(buckets["MITM"], bucketEntry{
			text:          "hostname = %INSERT% " + strings.Join(mitmInsertHosts, ", "),
			instanceID:    firstMITMInsert.instanceID,
			instanceAlias: firstMITMInsert.instanceAlias,
			sourceLine:    firstMITMInsert.sourceLine,
		})
	}
	for _, extra := range mitmOtherLines {
		if !containsBucketText(buckets["MITM"], extra.text) {
			buckets["MITM"] = append(buckets["MITM"], extra)
		}
	}

	overrideHits := applyOverrides(req.Overrides, buckets, &diagnostics, nil)

	// Evaluate DISABLE_CERT_VERIFY on the final merged+overridden buckets so
	// removing skip-server-cert-verify via override does not emit a stale risk.
	certDisabledAliases := make([]string, 0)
	certDisabledSeen := make(map[string]bool)
	certDisabledID := ""
	for _, sec := range []string{"General", "MITM"} {
		for _, ent := range buckets[sec] {
			if isCertVerifyDisabledLine(ent.text) && !certDisabledSeen[ent.instanceID] {
				certDisabledSeen[ent.instanceID] = true
				certDisabledAliases = append(certDisabledAliases, ent.instanceAlias)
				certDisabledID = ent.instanceID
			}
		}
	}

	if len(certDisabledAliases) > 0 {
		risk := Risk{
			Code:    "DISABLE_CERT_VERIFY",
			Message: "检测到关闭 HTTPS 证书校验（skip-server-cert-verify）",
			Detail:  "涉及模块：" + strings.Join(certDisabledAliases, ", ") + "。关闭证书校验会降低传输安全性，请确认来源可信。",
		}
		if len(certDisabledAliases) == 1 {
			risk.InstanceID = certDisabledID
			risk.InstanceAlias = certDisabledAliases[0]
		}
		risks = append(risks, risk)
	}

	if len(req.KnownPolicies) == 0 && sawRuleWithPolicy {
		addDiag(Diagnostic{
			Code:       diagPolicyListUnverified,
			Severity:   SeverityInfo,
			Section:    "Rule",
			Message:    "未配置常用策略清单，规则引用的策略名未做校验。",
			Suggestion: "可在系统设置中维护主配置策略名清单以启用策略引用校验。",
		})
	}

	outBlocks := []string{"#!name=" + subName}
	sourceMap := make([]SourceMapping, 0)
	mapByOutLine := make(map[int]SourceMapping)
	for _, sec := range supportedSectionOrder {
		entries := buckets[sec]
		if len(entries) == 0 {
			continue
		}
		outBlocks = append(outBlocks, "", "["+sec+"]")
		for _, ent := range entries {
			outBlocks = append(outBlocks, ent.text)
			outLine := len(outBlocks)
			m := SourceMapping{
				OutputLine:    outLine,
				Section:       sec,
				InstanceID:    ent.instanceID,
				InstanceAlias: ent.instanceAlias,
				SourceLine:    ent.sourceLine,
			}
			sourceMap = append(sourceMap, m)
			mapByOutLine[outLine] = m
		}
	}
	output := []byte(strings.Join(outBlocks, "\n") + "\n")

	// Post-assembly verification: ensure no residual placeholders survived.
	for i, line := range outBlocks {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "#!") || isCommentLine(trimmed) || sectionRE.MatchString(trimmed) {
			continue
		}
		if placeholderRE.MatchString(line) {
			m := mapByOutLine[i+1]
			addDiag(Diagnostic{
				Code:          diagResidualPlaceholder,
				Severity:      SeverityError,
				InstanceID:    m.InstanceID,
				InstanceAlias: m.InstanceAlias,
				Section:       defaultString(m.Section, "Body"),
				Line:          m.SourceLine,
				Message:       "编译产物第 " + itoa(i+1) + " 行仍包含未替换的参数占位符。",
				Suggestion:    "请检查参数声明与占位符拼写是否完全一致。",
			})
		}
	}

	if len(output) > MaxOutputBytes {
		addDiag(Diagnostic{
			Code:       diagOutputTooLarge,
			Severity:   SeverityError,
			Section:    "Output",
			Message:    "编译后的订阅产物超过 2 MiB 上限。",
			Suggestion: "请精简或拆分订阅包含的模块数量。",
		})
	}

	if len(outBlocks) == 1 || activeMembers == 0 {
		risks = append(risks, Risk{
			Code:    "EMPTY_MODULE",
			Message: "当前订阅为空（没有任何启用的规则）",
			Detail:  "清空发布前，建议确认你的 Surge 版本支持空模块，或先在手机 Surge 里关闭这个聚合模块。",
		})
	}

	sum := sha256.Sum256(output)
	return CompileResult{
		Output:       output,
		SHA256:       hex.EncodeToString(sum[:]),
		Diagnostics:  diagnostics,
		Risks:        risks,
		SourceMap:    sourceMap,
		OverrideHits: overrideHits,
	}, nil
}

type scriptMeta struct {
	scriptType string
	path       string
	pattern    string
}

func processAttributeLine(rhs, attrKey, sourceURL string) (string, scriptMeta, bool) {
	fields, _ := splitTopLevelComma(rhs)
	var meta scriptMeta
	unresolved := false
	modified := false
	for i, field := range fields {
		trimmedField := strings.TrimSpace(field)
		eq := strings.Index(trimmedField, "=")
		if eq <= 0 {
			continue
		}
		k := strings.ToLower(strings.TrimSpace(trimmedField[:eq]))
		v := strings.TrimSpace(trimmedField[eq+1:])
		switch k {
		case "type":
			meta.scriptType = strings.ToLower(unquoteSimple(v))
		case "pattern":
			meta.pattern = unquoteSimple(v)
		case attrKey:
			unquoted, quote := unquoteWithChar(v)
			resolved, isRel, ok := resolveAttributeURL(sourceURL, unquoted)
			if isRel && !ok {
				unresolved = true
				meta.path = unquoted
			} else if isRel && ok {
				meta.path = resolved
				if quote != 0 {
					v = string(quote) + resolved + string(quote)
				} else {
					v = resolved
				}
				fields[i] = strings.TrimSpace(trimmedField[:eq]) + "=" + v
				modified = true
			} else {
				meta.path = unquoted
			}
		}
	}
	if !modified {
		return rhs, meta, unresolved
	}
	out := make([]string, len(fields))
	for i, field := range fields {
		out[i] = strings.TrimSpace(field)
	}
	return strings.Join(out, ", "), meta, unresolved
}

type generalListState struct {
	rawKey        string
	op            string
	items         []string
	seen          map[string]bool
	bucketIdx     int
	instanceAlias string
	line          int
}

func (s *generalListState) appendItems(raw string) {
	for _, item := range strings.Split(raw, ",") {
		v := strings.TrimSpace(item)
		if v != "" && !s.seen[v] {
			s.seen[v] = true
			s.items = append(s.items, v)
		}
	}
}

func parseListOperator(rhs string) (op, rest string) {
	upper := strings.ToUpper(strings.TrimSpace(rhs))
	switch {
	case strings.HasPrefix(upper, "%APPEND%"):
		return "append", strings.TrimSpace(strings.TrimSpace(rhs)[len("%APPEND%"):])
	case strings.HasPrefix(upper, "%INSERT%"):
		return "insert", strings.TrimSpace(strings.TrimSpace(rhs)[len("%INSERT%"):])
	default:
		return "scalar", rhs
	}
}

func normalizeCommaSpacing(rhs string) string {
	fields, _ := splitTopLevelComma(rhs)
	out := make([]string, 0, len(fields))
	for _, field := range fields {
		t := strings.TrimSpace(field)
		if t != "" {
			out = append(out, t)
		}
	}
	return strings.Join(out, ", ")
}

func processMapLocalLine(line, sourceURL string) (string, bool) {
	// Scan line directly using ASCII case-insensitive matching so Unicode characters
	// whose lowercase UTF-8 byte length differs cannot shift byte indices or panic.
	const target = "data-file"
	for i := 0; i+len(target) <= len(line); i++ {
		if i > 0 {
			prev := line[i-1]
			if prev != ' ' && prev != '\t' && prev != ',' {
				continue
			}
		}
		if !strings.EqualFold(line[i:i+len(target)], target) {
			continue
		}
		j := i + len(target)
		for j < len(line) && (line[j] == ' ' || line[j] == '\t') {
			j++
		}
		if j >= len(line) || line[j] != '=' {
			continue
		}
		j++
		for j < len(line) && (line[j] == ' ' || line[j] == '\t') {
			j++
		}
		valStart := j
		valEnd := valStart
		if valStart < len(line) && (line[valStart] == '"' || line[valStart] == '\'') {
			q := line[valStart]
			valEnd = valStart + 1
			for valEnd < len(line) && line[valEnd] != q {
				valEnd++
			}
			if valEnd < len(line) {
				valEnd++
			}
		} else {
			for valEnd < len(line) && line[valEnd] != ' ' && line[valEnd] != '\t' && line[valEnd] != ',' {
				valEnd++
			}
		}
		rawVal := line[valStart:valEnd]
		unquoted, quote := unquoteWithChar(rawVal)
		resolved, isRel, ok := resolveAttributeURL(sourceURL, unquoted)
		if isRel && !ok {
			return line, true
		}
		if isRel && ok {
			newVal := resolved
			if quote != 0 {
				newVal = string(quote) + resolved + string(quote)
			}
			return line[:valStart] + newVal + line[valEnd:], false
		}
		return line, false
	}
	return line, false
}

func resolveAttributeURL(sourceURL, rawRef string) (resolved string, isRelative bool, ok bool) {
	rawRef = strings.TrimSpace(rawRef)
	if rawRef == "" || strings.Contains(rawRef, "{{{") {
		return rawRef, true, false
	}
	lower := strings.ToLower(rawRef)
	if strings.HasPrefix(lower, "https://") || strings.HasPrefix(lower, "http://") {
		return rawRef, false, true
	}
	ref, err := url.Parse(rawRef)
	if err != nil {
		return rawRef, true, false
	}
	if ref.Scheme != "" {
		// Explicit non-HTTP scheme (e.g. inline/data URI); leave untouched.
		return rawRef, false, true
	}
	isRelative = true
	if strings.TrimSpace(sourceURL) == "" {
		return rawRef, true, false
	}
	base, err := url.Parse(strings.TrimSpace(sourceURL))
	if err != nil || !strings.EqualFold(base.Scheme, "https") || base.Host == "" {
		return rawRef, true, false
	}
	base.RawQuery = ""
	base.ForceQuery = false
	base.Fragment = ""
	target := base.ResolveReference(ref)
	if !strings.EqualFold(target.Scheme, "https") || target.Host == "" {
		return rawRef, true, false
	}
	return target.String(), true, true
}

func unquoteWithChar(s string) (string, rune) {
	if len(s) >= 2 && ((s[0] == '"' && s[len(s)-1] == '"') || (s[0] == '\'' && s[len(s)-1] == '\'')) {
		return s[1 : len(s)-1], rune(s[0])
	}
	return s, 0
}

func unquoteSimple(s string) string {
	val, _ := unquoteWithChar(s)
	return val
}

func scriptExecOverlaps(a scriptExecSeen, b scriptMeta) bool {
	if a.scriptType != b.scriptType {
		return false
	}
	if a.pattern == "" && b.pattern == "" {
		return true
	}
	return a.pattern == b.pattern
}

func stripInlineComment(line string) string {
	var quote rune
	escaped := false
	for i := 0; i < len(line); i++ {
		ch := line[i]
		if quote != 0 {
			if escaped {
				escaped = false
				continue
			}
			if ch == '\\' {
				escaped = true
				continue
			}
			if rune(ch) == quote {
				quote = 0
			}
			continue
		}
		if ch == '"' || ch == '\'' {
			quote = rune(ch)
			continue
		}
		if ch == '/' && i+1 < len(line) && line[i+1] == '/' {
			if i == 0 || line[i-1] == ' ' || line[i-1] == '\t' {
				return line[:i]
			}
		}
		if ch == '#' && (i == 0 || line[i-1] == ' ' || line[i-1] == '\t') {
			return line[:i]
		}
	}
	return line
}

func extractRulePolicy(line string) string {
	line = strings.TrimSpace(stripInlineComment(line))
	if line == "" {
		return ""
	}
	parts := splitRuleFields(line)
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

func ruleMatchKey(line string) string {
	line = strings.TrimSpace(stripInlineComment(line))
	if line == "" {
		return ""
	}
	parts := splitRuleFields(line)
	if len(parts) < 2 {
		return ""
	}
	return "Rule|" + strings.ToUpper(strings.TrimSpace(parts[0])) + "," + strings.TrimSpace(parts[1])
}

func patternMatchKey(section, line string) string {
	fields := strings.Fields(stripInlineComment(line))
	if len(fields) == 0 {
		return ""
	}
	if (section == "Header Rewrite" || section == "Body Rewrite") && len(fields) >= 2 {
		return section + "|" + strings.ToLower(fields[0]) + "|" + fields[1]
	}
	return section + "|" + fields[0]
}

func isTruthyValue(raw string) bool {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

func containsString(list []string, target string) bool {
	for _, item := range list {
		if item == target {
			return true
		}
	}
	return false
}

func containsBucketText(list []bucketEntry, target string) bool {
	for _, item := range list {
		if item.text == target {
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
