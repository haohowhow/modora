package surge

import (
	"strconv"
	"strings"
	"unicode"
)

const maxReqDepth = 64

var allowedSystems = map[string]bool{
	"ios":   true,
	"macos": true,
	"tvos":  true,
}

func evalSystem(spec, platform string, inst ModuleInput, line int) []Diagnostic {
	spec = strings.TrimSpace(spec)
	if spec == "" {
		return nil
	}
	if line <= 0 {
		line = 1
	}
	var diags []Diagnostic
	allowed := make(map[string]bool)
	for _, rawPart := range strings.Split(spec, ",") {
		tok := strings.ToLower(strings.TrimSpace(rawPart))
		if tok == "" || !allowedSystems[tok] {
			diags = append(diags, Diagnostic{
				Code:          diagUnsupportedSystem,
				Severity:      SeverityError,
				InstanceID:    inst.InstanceID,
				InstanceAlias: inst.Alias,
				Section:       "Metadata",
				Line:          line,
				Message:       "模块 #!system 包含不支持的系统标识「" + strings.TrimSpace(rawPart) + "」。",
				Suggestion:    "仅支持 ios、macos、tvos，请检查模块元数据或暂时关闭此模块。",
			})
			continue
		}
		allowed[tok] = true
	}
	if len(diags) > 0 {
		return diags
	}
	target := strings.ToLower(strings.TrimSpace(platform))
	if target == "" {
		return []Diagnostic{{
			Code:          diagSystemUnknown,
			Severity:      SeverityError,
			InstanceID:    inst.InstanceID,
			InstanceAlias: inst.Alias,
			Section:       "Metadata",
			Line:          line,
			Message:       "模块限定了适用系统（" + spec + "），但订阅未指定目标平台。",
			Suggestion:    "请在订阅设置中选择 ios 或 macos 后重新预览。",
		}}
	}
	if !allowed[target] {
		return []Diagnostic{{
			Code:          diagSystemIncompatible,
			Severity:      SeverityError,
			InstanceID:    inst.InstanceID,
			InstanceAlias: inst.Alias,
			Section:       "Metadata",
			Line:          line,
			Message:       "模块仅支持系统「" + spec + "」，与当前订阅目标平台「" + platform + "」不兼容。",
			Suggestion:    "请从此订阅移除或禁用该模块，或改用匹配目标平台的订阅。",
		}}
	}
	return nil
}

type reqTokenKind int

const (
	tokEOF reqTokenKind = iota
	tokLParen
	tokRParen
	tokAnd
	tokOr
	tokNot
	tokOp
	tokWord
	tokString
)

type reqToken struct {
	kind reqTokenKind
	text string
}

func tokenizeRequirement(expr string) ([]reqToken, bool) {
	tokens := make([]reqToken, 0)
	runes := []rune(expr)
	for i := 0; i < len(runes); {
		r := runes[i]
		if unicode.IsSpace(r) {
			i++
			continue
		}
		switch r {
		case '(':
			tokens = append(tokens, reqToken{kind: tokLParen, text: "("})
			i++
		case ')':
			tokens = append(tokens, reqToken{kind: tokRParen, text: ")"})
			i++
		case '&':
			if i+1 < len(runes) && runes[i+1] == '&' {
				tokens = append(tokens, reqToken{kind: tokAnd, text: "&&"})
				i += 2
				continue
			}
			return nil, false
		case '|':
			if i+1 < len(runes) && runes[i+1] == '|' {
				tokens = append(tokens, reqToken{kind: tokOr, text: "||"})
				i += 2
				continue
			}
			return nil, false
		case '!':
			if i+1 < len(runes) && runes[i+1] == '=' {
				tokens = append(tokens, reqToken{kind: tokOp, text: "!="})
				i += 2
				continue
			}
			tokens = append(tokens, reqToken{kind: tokNot, text: "!"})
			i++
		case '=':
			if i+1 < len(runes) && runes[i+1] == '=' {
				tokens = append(tokens, reqToken{kind: tokOp, text: "=="})
				i += 2
				continue
			}
			return nil, false
		case '>':
			if i+1 < len(runes) && runes[i+1] == '=' {
				tokens = append(tokens, reqToken{kind: tokOp, text: ">="})
				i += 2
				continue
			}
			tokens = append(tokens, reqToken{kind: tokOp, text: ">"})
			i++
		case '<':
			if i+1 < len(runes) && runes[i+1] == '=' {
				tokens = append(tokens, reqToken{kind: tokOp, text: "<="})
				i += 2
				continue
			}
			tokens = append(tokens, reqToken{kind: tokOp, text: "<"})
			i++
		case '\'', '"':
			quote := r
			i++
			var b strings.Builder
			closed := false
			for i < len(runes) {
				ch := runes[i]
				i++
				if ch == quote {
					closed = true
					break
				}
				b.WriteRune(ch)
			}
			if !closed {
				return nil, false
			}
			tokens = append(tokens, reqToken{kind: tokString, text: b.String()})
		default:
			if !isReqWordRune(r) {
				return nil, false
			}
			start := i
			for i < len(runes) && isReqWordRune(runes[i]) {
				i++
			}
			tokens = append(tokens, reqToken{kind: tokWord, text: string(runes[start:i])})
		}
	}
	tokens = append(tokens, reqToken{kind: tokEOF})
	return tokens, true
}

func isReqWordRune(r rune) bool {
	return (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '.' || r == '-'
}

type reqValue struct {
	matched     bool
	unsupported bool
	unmetReason string
}

func combineReqValues(a, b reqValue, isAnd bool) reqValue {
	if a.unsupported || b.unsupported {
		return reqValue{unsupported: true}
	}
	// Kleene 3-valued logic: known-true short-circuits OR, known-false short-circuits AND.
	if !isAnd {
		if (a.unmetReason == "" && a.matched) || (b.unmetReason == "" && b.matched) {
			return reqValue{matched: true}
		}
	} else {
		if (a.unmetReason == "" && !a.matched) || (b.unmetReason == "" && !b.matched) {
			return reqValue{matched: false}
		}
	}
	if a.unmetReason != "" {
		return reqValue{unmetReason: a.unmetReason}
	}
	if b.unmetReason != "" {
		return reqValue{unmetReason: b.unmetReason}
	}
	if isAnd {
		return reqValue{matched: a.matched && b.matched}
	}
	return reqValue{matched: a.matched || b.matched}
}

type reqParser struct {
	tokens      []reqToken
	pos         int
	platform    string
	coreVersion string
}

func (p *reqParser) peek() reqToken {
	if p.pos >= len(p.tokens) {
		return reqToken{kind: tokEOF}
	}
	return p.tokens[p.pos]
}

func (p *reqParser) next() reqToken {
	tok := p.peek()
	if p.pos < len(p.tokens) {
		p.pos++
	}
	return tok
}

func (p *reqParser) parseOr(depth int) reqValue {
	if depth > maxReqDepth {
		return reqValue{unsupported: true}
	}
	left := p.parseAnd(depth + 1)
	for p.peek().kind == tokOr {
		p.next()
		right := p.parseAnd(depth + 1)
		left = combineReqValues(left, right, false)
	}
	return left
}

func (p *reqParser) parseAnd(depth int) reqValue {
	if depth > maxReqDepth {
		return reqValue{unsupported: true}
	}
	left := p.parseUnary(depth + 1)
	for p.peek().kind == tokAnd {
		p.next()
		right := p.parseUnary(depth + 1)
		left = combineReqValues(left, right, true)
	}
	return left
}

func (p *reqParser) parseUnary(depth int) reqValue {
	if depth > maxReqDepth {
		return reqValue{unsupported: true}
	}
	if p.peek().kind == tokNot {
		p.next()
		val := p.parseUnary(depth + 1)
		if val.unsupported || val.unmetReason != "" {
			return val
		}
		val.matched = !val.matched
		return val
	}
	return p.parsePrimary(depth + 1)
}

func (p *reqParser) parsePrimary(depth int) reqValue {
	if depth > maxReqDepth {
		return reqValue{unsupported: true}
	}
	tok := p.peek()
	if tok.kind == tokLParen {
		p.next()
		val := p.parseOr(depth + 1)
		if p.next().kind != tokRParen {
			return reqValue{unsupported: true}
		}
		return val
	}
	if tok.kind != tokWord && tok.kind != tokString {
		return reqValue{unsupported: true}
	}
	lhs := p.next()
	opTok := p.peek()
	if opTok.kind != tokOp {
		return reqValue{unsupported: true}
	}
	p.next()
	rhs := p.next()
	if rhs.kind != tokWord && rhs.kind != tokString {
		return reqValue{unsupported: true}
	}
	return p.evalComparison(lhs, opTok.text, rhs)
}

func (p *reqParser) evalComparison(lhs reqToken, op string, rhs reqToken) reqValue {
	lhsIdent := ""
	if lhs.kind == tokWord {
		lhsIdent = strings.ToUpper(lhs.text)
	}
	rhsIdent := ""
	if rhs.kind == tokWord {
		rhsIdent = strings.ToUpper(rhs.text)
	}
	switch {
	case isAllowedReqIdent(lhsIdent) && !isAllowedReqIdent(rhsIdent):
		return p.compareIdent(lhsIdent, op, rhs.text)
	case !isAllowedReqIdent(lhsIdent) && isAllowedReqIdent(rhsIdent):
		return p.compareIdent(rhsIdent, invertOp(op), lhs.text)
	default:
		return reqValue{unsupported: true}
	}
}

func isAllowedReqIdent(name string) bool {
	return name == "CORE_VERSION" || name == "SYSTEM"
}

func invertOp(op string) string {
	switch op {
	case "<":
		return ">"
	case "<=":
		return ">="
	case ">":
		return "<"
	case ">=":
		return "<="
	default:
		return op
	}
}

func (p *reqParser) compareIdent(ident, op, literal string) reqValue {
	switch ident {
	case "CORE_VERSION":
		targetVer, ok := parseVersion(literal)
		if !ok {
			return reqValue{unsupported: true}
		}
		if strings.TrimSpace(p.coreVersion) == "" {
			return reqValue{unmetReason: "订阅未配置目标 Surge 核心版本，无法校验 CORE_VERSION 条件"}
		}
		curVer, ok := parseVersion(p.coreVersion)
		if !ok {
			return reqValue{unsupported: true}
		}
		cmp := compareVersions(curVer, targetVer)
		return reqValue{matched: applyCmp(cmp, op)}
	case "SYSTEM":
		if op != "==" && op != "!=" {
			return reqValue{unsupported: true}
		}
		want := strings.ToLower(strings.TrimSpace(literal))
		if !allowedSystems[want] {
			return reqValue{unsupported: true}
		}
		cur := strings.ToLower(strings.TrimSpace(p.platform))
		if cur == "" {
			return reqValue{unmetReason: "订阅未配置目标平台，无法校验 SYSTEM 条件"}
		}
		eq := cur == want
		if op == "!=" {
			return reqValue{matched: !eq}
		}
		return reqValue{matched: eq}
	default:
		return reqValue{unsupported: true}
	}
}

func parseVersion(raw string) ([]int, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, false
	}
	parts := strings.Split(raw, ".")
	out := make([]int, 0, len(parts))
	for _, part := range parts {
		if part == "" {
			return nil, false
		}
		n, err := strconv.Atoi(part)
		if err != nil || n < 0 {
			return nil, false
		}
		out = append(out, n)
	}
	return out, len(out) > 0
}

func compareVersions(a, b []int) int {
	n := len(a)
	if len(b) > n {
		n = len(b)
	}
	for i := 0; i < n; i++ {
		av, bv := 0, 0
		if i < len(a) {
			av = a[i]
		}
		if i < len(b) {
			bv = b[i]
		}
		if av < bv {
			return -1
		}
		if av > bv {
			return 1
		}
	}
	return 0
}

func applyCmp(cmp int, op string) bool {
	switch op {
	case "==":
		return cmp == 0
	case "!=":
		return cmp != 0
	case ">=":
		return cmp >= 0
	case "<=":
		return cmp <= 0
	case ">":
		return cmp > 0
	case "<":
		return cmp < 0
	default:
		return false
	}
}

func evalRequirement(expr, platform, coreVersion string, inst ModuleInput, line int) []Diagnostic {
	expr = strings.TrimSpace(expr)
	if expr == "" {
		return nil
	}
	if line <= 0 {
		line = 1
	}
	tokens, ok := tokenizeRequirement(expr)
	if !ok {
		return []Diagnostic{{
			Code:          diagUnsupportedRequirement,
			Severity:      SeverityError,
			InstanceID:    inst.InstanceID,
			InstanceAlias: inst.Alias,
			Section:       "Metadata",
			Line:          line,
			Message:       "无法安全解析 #!requirement 表达式「" + expr + "」。",
			Suggestion:    "目前支持 CORE_VERSION / SYSTEM 比较及 &&、||、!、括号表达式，请确认或暂时关闭此模块。",
		}}
	}
	p := &reqParser{tokens: tokens, platform: platform, coreVersion: coreVersion}
	val := p.parseOr(0)
	if val.unsupported || p.peek().kind != tokEOF {
		return []Diagnostic{{
			Code:          diagUnsupportedRequirement,
			Severity:      SeverityError,
			InstanceID:    inst.InstanceID,
			InstanceAlias: inst.Alias,
			Section:       "Metadata",
			Line:          line,
			Message:       "模块 #!requirement 包含不支持的语法或变量「" + expr + "」。",
			Suggestion:    "目前支持 CORE_VERSION / SYSTEM 比较及 &&、||、!、括号表达式，请确认或暂时关闭此模块。",
		}}
	}
	if val.unmetReason != "" {
		return []Diagnostic{{
			Code:          diagRequirementUnmet,
			Severity:      SeverityError,
			InstanceID:    inst.InstanceID,
			InstanceAlias: inst.Alias,
			Section:       "Metadata",
			Line:          line,
			Message:       val.unmetReason + "（条件：" + expr + "）。",
			Suggestion:    "请在订阅设置中补全目标平台和核心版本，或暂时关闭此模块。",
		}}
	}
	if !val.matched {
		return []Diagnostic{{
			Code:          diagRequirementUnmet,
			Severity:      SeverityError,
			InstanceID:    inst.InstanceID,
			InstanceAlias: inst.Alias,
			Section:       "Metadata",
			Line:          line,
			Message:       "当前订阅不满足模块运行条件（" + expr + "）。",
			Suggestion:    "请升级订阅配置的目标核心版本、切换匹配平台，或暂时关闭此模块。",
		}}
	}
	return nil
}
