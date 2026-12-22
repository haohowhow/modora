package release

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
)

const maxLCSCells = 2_000_000

// computeDiff produces a deterministic line diff with common prefix/suffix trimming
// and a bounded flat LCS DP table so multi-megabyte rule modules can never OOM.
func computeDiff(oldText, newText string) []DiffLine {
	oldLines := strings.Split(oldText, "\n")
	newLines := strings.Split(newText, "\n")
	if len(oldLines) == 1 && oldLines[0] == "" {
		oldLines = oldLines[:0]
	}
	if len(newLines) == 1 && newLines[0] == "" {
		newLines = newLines[:0]
	}
	m, n := len(oldLines), len(newLines)

	prefix := 0
	for prefix < m && prefix < n && oldLines[prefix] == newLines[prefix] {
		prefix++
	}
	suffix := 0
	for suffix < m-prefix && suffix < n-prefix && oldLines[m-1-suffix] == newLines[n-1-suffix] {
		suffix++
	}

	result := make([]DiffLine, 0, m+n-2*prefix-2*suffix+prefix+suffix)
	for i := 0; i < prefix; i++ {
		o, nn := i+1, i+1
		result = append(result, DiffLine{Type: "context", OldLine: &o, NewLine: &nn, Text: oldLines[i]})
	}

	midOld := oldLines[prefix : m-suffix]
	midNew := newLines[prefix : n-suffix]
	mm, mn := len(midOld), len(midNew)
	oldBase, newBase := prefix+1, prefix+1

	switch {
	case mm == 0:
		for j := 0; j < mn; j++ {
			nn := newBase + j
			result = append(result, DiffLine{Type: "add", NewLine: &nn, Text: midNew[j]})
		}
	case mn == 0:
		for i := 0; i < mm; i++ {
			o := oldBase + i
			result = append(result, DiffLine{Type: "remove", OldLine: &o, Text: midOld[i]})
		}
	case int64(mm)*int64(mn) <= maxLCSCells:
		width := mn + 1
		dp := make([]int32, (mm+1)*width)
		for i := mm - 1; i >= 0; i-- {
			rowOff := i * width
			nextRowOff := (i + 1) * width
			for j := mn - 1; j >= 0; j-- {
				if midOld[i] == midNew[j] {
					dp[rowOff+j] = dp[nextRowOff+j+1] + 1
				} else if dp[nextRowOff+j] >= dp[rowOff+j+1] {
					dp[rowOff+j] = dp[nextRowOff+j]
				} else {
					dp[rowOff+j] = dp[rowOff+j+1]
				}
			}
		}
		i, j := 0, 0
		for i < mm && j < mn {
			if midOld[i] == midNew[j] {
				o, nn := oldBase+i, newBase+j
				result = append(result, DiffLine{Type: "context", OldLine: &o, NewLine: &nn, Text: midOld[i]})
				i++
				j++
			} else if dp[(i+1)*width+j] >= dp[i*width+j+1] {
				o := oldBase + i
				result = append(result, DiffLine{Type: "remove", OldLine: &o, Text: midOld[i]})
				i++
			} else {
				nn := newBase + j
				result = append(result, DiffLine{Type: "add", NewLine: &nn, Text: midNew[j]})
				j++
			}
		}
		for i < mm {
			o := oldBase + i
			result = append(result, DiffLine{Type: "remove", OldLine: &o, Text: midOld[i]})
			i++
		}
		for j < mn {
			nn := newBase + j
			result = append(result, DiffLine{Type: "add", NewLine: &nn, Text: midNew[j]})
			j++
		}
	default:
		// Bounded O(M+N) fallback for huge diffs (>2M DP cells).
		for i := 0; i < mm; i++ {
			o := oldBase + i
			result = append(result, DiffLine{Type: "remove", OldLine: &o, Text: midOld[i]})
		}
		for j := 0; j < mn; j++ {
			nn := newBase + j
			result = append(result, DiffLine{Type: "add", NewLine: &nn, Text: midNew[j]})
		}
	}

	for k := 0; k < suffix; k++ {
		o := m - suffix + k + 1
		nn := n - suffix + k + 1
		result = append(result, DiffLine{Type: "context", OldLine: &o, NewLine: &nn, Text: oldLines[m-suffix+k]})
	}
	return result
}

type artifactScript struct {
	Name       string
	Definition string
	IsCron     bool
}

type artifactSets struct {
	Rules         []string
	MitmHostnames []string
	Scripts       []artifactScript
}

func extractArtifactSets(artifact string) artifactSets {
	sets := artifactSets{Rules: []string{}, MitmHostnames: []string{}, Scripts: []artifactScript{}}
	section := ""
	for _, rawLine := range strings.Split(strings.ReplaceAll(artifact, "\r\n", "\n"), "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, "//") || strings.HasPrefix(line, ";") {
			continue
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			section = strings.TrimSpace(line[1 : len(line)-1])
			continue
		}
		switch section {
		case "Rule", "URL Rewrite", "Header Rewrite", "Body Rewrite", "Map Local":
			sets.Rules = append(sets.Rules, line)
		case "MITM":
			lower := strings.ToLower(line)
			if !strings.HasPrefix(lower, "hostname") {
				continue
			}
			eq := strings.Index(line, "=")
			if eq < 0 {
				continue
			}
			rhs := strings.TrimSpace(line[eq+1:])
			upper := strings.ToUpper(rhs)
			if strings.HasPrefix(upper, "%APPEND%") {
				rhs = strings.TrimSpace(rhs[len("%APPEND%"):])
			} else if strings.HasPrefix(upper, "%INSERT%") {
				rhs = strings.TrimSpace(rhs[len("%INSERT%"):])
			}
			for _, item := range strings.Split(rhs, ",") {
				host := strings.TrimSpace(item)
				if host != "" && !containsString(sets.MitmHostnames, host) {
					sets.MitmHostnames = append(sets.MitmHostnames, host)
				}
			}
		case "Script":
			eq := strings.Index(line, "=")
			if eq <= 0 {
				continue
			}
			name := strings.TrimSpace(line[:eq])
			rhs := strings.TrimSpace(line[eq+1:])
			normDef, isCron := parseArtifactScriptDef(rhs)
			sets.Scripts = append(sets.Scripts, artifactScript{Name: name, Definition: normDef, IsCron: isCron})
		}
	}
	return sets
}

func parseArtifactScriptDef(rhs string) (normDef string, isCron bool) {
	parts := make([]string, 0)
	var cur strings.Builder
	var quote rune
	escaped := false
	for _, r := range rhs {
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
		if r == '"' || r == '\'' {
			quote = r
			cur.WriteRune(r)
		} else if r == ',' {
			parts = append(parts, strings.TrimSpace(cur.String()))
			cur.Reset()
		} else {
			cur.WriteRune(r)
		}
	}
	parts = append(parts, strings.TrimSpace(cur.String()))
	clean := make([]string, 0, len(parts))
	for _, p := range parts {
		if p == "" {
			continue
		}
		if k, v, ok := strings.Cut(p, "="); ok {
			kl := strings.ToLower(strings.TrimSpace(k))
			vt := strings.TrimSpace(v)
			if kl == "type" {
				unq := vt
				if len(unq) >= 2 && ((unq[0] == '"' && unq[len(unq)-1] == '"') || (unq[0] == '\'' && unq[len(unq)-1] == '\'')) {
					unq = unq[1 : len(unq)-1]
				}
				if strings.EqualFold(strings.TrimSpace(unq), "cron") {
					isCron = true
				}
			}
			clean = append(clean, kl+"="+vt)
		} else {
			clean = append(clean, p)
		}
	}
	return strings.Join(clean, ","), isCron
}

func containsString(list []string, target string) bool {
	for _, item := range list {
		if item == target {
			return true
		}
	}
	return false
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}
