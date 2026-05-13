package replay

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
)

const DefaultFixtureDir = "testdata"

type Event struct {
	Sec     float64
	Message string
}

func FixturePath(t testing.TB, fixtureDir, filename string) string {
	t.Helper()

	filename = strings.TrimSpace(filename)
	if filename == "" {
		t.Fatalf("fixture filename is empty")
	}

	fixtureDir = strings.TrimSpace(fixtureDir)
	if fixtureDir == "" {
		fixtureDir = DefaultFixtureDir
	}

	candidates := []string{
		filepath.Join(fixtureDir, filename),
		filepath.Join("..", fixtureDir, filename),
	}
	for _, p := range candidates {
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}

	t.Fatalf("fixture not found: %s (tried: %v)", filename, candidates)
	return ""
}

func LoadFixtureLines(t testing.TB, fixtureDir, filename string) []string {
	t.Helper()

	p := FixturePath(t, fixtureDir, filename)
	f, err := os.Open(p)
	if err != nil {
		t.Fatalf("open fixture %s: %v", p, err)
	}
	defer f.Close()

	var lines []string
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		lines = append(lines, line)
	}
	if err := sc.Err(); err != nil {
		t.Fatalf("scan fixture %s: %v", p, err)
	}
	if len(lines) == 0 {
		t.Fatalf("no lines parsed from %s", p)
	}
	return lines
}

func LoadFixtureEvents(t testing.TB, fixtureDir, filename string) []Event {
	t.Helper()

	p := FixturePath(t, fixtureDir, filename)
	f, err := os.Open(p)
	if err != nil {
		t.Fatalf("open fixture %s: %v", p, err)
	}
	defer f.Close()

	var events []Event
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		sec, msg, ok := ParseBracketSecondsLine(line)
		if !ok {
			continue
		}
		events = append(events, Event{Sec: sec, Message: msg})
	}
	if err := sc.Err(); err != nil {
		t.Fatalf("scan fixture %s: %v", p, err)
	}
	if len(events) == 0 {
		t.Fatalf("no events parsed from %s", p)
	}
	return events
}

func ParseBracketSecondsLine(line string) (sec float64, msg string, ok bool) {
	if !strings.HasPrefix(line, "[") {
		return 0, "", false
	}
	end := strings.Index(line, "s]")
	if end <= 1 {
		return 0, "", false
	}
	raw := strings.TrimSpace(strings.TrimPrefix(line[:end], "["))
	v, err := strconv.ParseFloat(raw, 64)
	if err != nil {
		return 0, "", false
	}
	msg = strings.TrimSpace(line[end+2:])
	return v, msg, true
}

func ExtractDTSValues(lines []string) []int64 {
	var out []int64
	for _, ln := range lines {
		idx := strings.Index(ln, "dts=")
		if idx < 0 {
			idx = strings.Index(ln, "DTS=")
		}
		if idx < 0 {
			continue
		}
		rest := ln[idx+4:]
		end := 0
		for end < len(rest) {
			ch := rest[end]
			if (ch >= '0' && ch <= '9') || ch == '-' {
				end++
				continue
			}
			break
		}
		if end == 0 {
			continue
		}
		v, err := strconv.ParseInt(rest[:end], 10, 64)
		if err != nil {
			continue
		}
		out = append(out, v)
	}
	return out
}

func UniqStrings(in []string) []string {
	seen := make(map[string]struct{}, len(in))
	var out []string
	for _, v := range in {
		if _, ok := seen[v]; ok {
			continue
		}
		seen[v] = struct{}{}
		out = append(out, v)
	}
	sort.Strings(out)
	return out
}

func AssertNoForbiddenSubstrings(t testing.TB, lines []string, forbidden []string) {
	t.Helper()

	var matches []string
	for _, ln := range lines {
		for _, f := range forbidden {
			if f == "" {
				continue
			}
			if strings.Contains(ln, f) {
				matches = append(matches, f)
			}
		}
	}
	if len(matches) != 0 {
		t.Fatalf("forbidden substrings matched=%v", UniqStrings(matches))
	}
}

func AssertStrictlyMonotonic(t testing.TB, values []int64, label string) {
	t.Helper()
	if len(values) < 2 {
		return
	}
	for i := 1; i < len(values); i++ {
		if values[i] <= values[i-1] {
			if label == "" {
				label = "value"
			}
			t.Fatalf("%s must be strictly monotonic: %s[%d]=%d <= %s[%d]=%d (sequence=%v)",
				label, label, i, values[i], label, i-1, values[i-1], values)
		}
	}
}

func MustFormatEventLines(events []Event) []string {
	lines := make([]string, 0, len(events))
	for i, e := range events {
		lines = append(lines, fmt.Sprintf("event[%d] t=%.3fs %s", i, e.Sec, e.Message))
	}
	return lines
}
