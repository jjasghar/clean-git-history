package redact

import (
	"bytes"
	"sort"
	"strings"
)

const DefaultMarker = "[REDACTED]"

// Mode controls how patterns are applied to file (or message) text.
type Mode string

const (
	// ModeLine replaces any line that contains a pattern with a single marker line.
	ModeLine Mode = "line"
	// ModeSubstring replaces each pattern occurrence with the marker (longer patterns first).
	ModeSubstring Mode = "substring"
)

// Prepared holds sorted patterns for efficient application.
type Prepared struct {
	Patterns []string
	Mode     Mode
	Marker   string
}

// Prepare sorts patterns (substring mode: longest first to reduce accidental partial replacements).
func Prepare(patterns []string, mode Mode, marker string) *Prepared {
	p := append([]string(nil), patterns...)
	if mode == ModeSubstring {
		sort.Slice(p, func(i, j int) bool { return len(p[i]) > len(p[j]) })
	}
	if marker == "" {
		marker = DefaultMarker
	}
	return &Prepared{Patterns: p, Mode: mode, Marker: marker}
}

// Apply returns new content and whether anything changed.
func (pr *Prepared) Apply(content []byte) ([]byte, bool) {
	if len(pr.Patterns) == 0 {
		return content, false
	}
	switch pr.Mode {
	case ModeLine:
		return applyLine(content, pr.Patterns, pr.Marker)
	default:
		return applySubstring(content, pr.Patterns, pr.Marker)
	}
}

func applyLine(content []byte, patterns []string, marker string) ([]byte, bool) {
	lines := bytes.Split(content, []byte("\n"))
	changed := false
	for i, line := range lines {
		if lineContainsAny(line, patterns) {
			lines[i] = []byte(marker)
			changed = true
		}
	}
	if !changed {
		return content, false
	}
	return bytes.Join(lines, []byte("\n")), true
}

func lineContainsAny(line []byte, patterns []string) bool {
	s := string(line)
	for _, pat := range patterns {
		if pat != "" && strings.Contains(s, pat) {
			return true
		}
	}
	return false
}

func applySubstring(content []byte, patterns []string, marker string) ([]byte, bool) {
	out := append([]byte(nil), content...)
	changed := false
	for _, pat := range patterns {
		if pat == "" {
			continue
		}
		if !bytes.Contains(out, []byte(pat)) {
			continue
		}
		out = bytes.ReplaceAll(out, []byte(pat), []byte(marker))
		changed = true
	}
	if !changed {
		return content, false
	}
	return out, true
}

// LooksBinary returns true if NUL appears in the first 8KiB (common git heuristic).
func LooksBinary(b []byte) bool {
	const sniff = 8192
	n := len(b)
	if n > sniff {
		n = sniff
	}
	return bytes.IndexByte(b[:n], 0) >= 0
}
