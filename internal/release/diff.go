package release

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
)

// computeDiff produces a deterministic LCS line diff matching the frontend prototype.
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
	dp := make([][]int, m+1)
	for i := range dp {
		dp[i] = make([]int, n+1)
	}
	for i := m - 1; i >= 0; i-- {
		for j := n - 1; j >= 0; j-- {
			if oldLines[i] == newLines[j] {
				dp[i][j] = dp[i+1][j+1] + 1
			} else if dp[i+1][j] >= dp[i][j+1] {
				dp[i][j] = dp[i+1][j]
			} else {
				dp[i][j] = dp[i][j+1]
			}
		}
	}
	result := make([]DiffLine, 0)
	i, j := 0, 0
	oldNum, newNum := 1, 1
	for i < m && j < n {
		if oldLines[i] == newLines[j] {
			o, nn := oldNum, newNum
			result = append(result, DiffLine{Type: "context", OldLine: &o, NewLine: &nn, Text: oldLines[i]})
			i++
			j++
			oldNum++
			newNum++
		} else if dp[i+1][j] >= dp[i][j+1] {
			o := oldNum
			result = append(result, DiffLine{Type: "remove", OldLine: &o, Text: oldLines[i]})
			i++
			oldNum++
		} else {
			nn := newNum
			result = append(result, DiffLine{Type: "add", NewLine: &nn, Text: newLines[j]})
			j++
			newNum++
		}
	}
	for i < m {
		o := oldNum
		result = append(result, DiffLine{Type: "remove", OldLine: &o, Text: oldLines[i]})
		i++
		oldNum++
	}
	for j < n {
		nn := newNum
		result = append(result, DiffLine{Type: "add", NewLine: &nn, Text: newLines[j]})
		j++
		newNum++
	}
	return result
}

type artifactScript struct {
	Name   string
	IsCron bool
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
			rhs := line[eq+1:]
			isCron := strings.Contains(strings.ToLower(rhs), "type=cron")
			sets.Scripts = append(sets.Scripts, artifactScript{Name: name, IsCron: isCron})
		}
	}
	return sets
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
