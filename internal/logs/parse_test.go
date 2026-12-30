package logs

import (
	"slices"
	"strings"
	"testing"
	"time"
)

func shown(entries []LogEntry) []string {
	var lines []string
	for _, entry := range entries {
		lines = append(lines, entry.Timestamp.Format("05.000")+" "+entry.Source+" "+entry.Message)
	}
	return lines
}

func TestStackLogsAreReadByTimeAcrossContainers(t *testing.T) {
	output := "web-1     | 2026-12-30T18:07:27.734Z listening | ready\r\n" +
		"web-1     | 2026-12-30T18:07:29.739Z     at main.go:12\n" +
		"worker-1  | 2026-12-30T18:07:27.580Z started\n" +
		"worker-1  | 2026-12-30T18:07:28.581Z \n"
	want := []string{
		"27.580 worker-1 started",
		"27.734 web-1 listening | ready",
		"28.581 worker-1 ",
		"29.739 web-1     at main.go:12",
	}
	if got := shown(parseLogs(output, "", true)); !slices.Equal(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestContainerLogsKeepTextThatLooksLikeASource(t *testing.T) {
	got := shown(parseLogs("2026-12-30T18:07:28.000Z b | c\n2026-12-30T18:07:27.000Z a\n", "web-1", true))
	if want := []string{"27.000 web-1 a", "28.000 web-1 b | c"}; !slices.Equal(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestLinesAfterAVeryLongOneAreKept(t *testing.T) {
	long := strings.Repeat("x", 200_000)
	entries := parseLogs("before\n"+long+"\nafter\n", "web-1", false)
	if len(entries) != 3 || entries[1].Message != long || entries[2].Message != "after" {
		t.Fatalf("got %d entries", len(entries))
	}
}

func TestLinesWithoutATimeKeepTheirOrder(t *testing.T) {
	before := time.Now()
	entries := parseLogs("web-1  | b\nweb-1  | a\n", "", false)
	if len(entries) != 2 || entries[0].Message != "b" || entries[1].Message != "a" || entries[0].Timestamp.Before(before) {
		t.Fatalf("got %+v", entries)
	}
}

func TestLevels(t *testing.T) {
	for message, want := range map[string]string{"ERROR: no": "error", "a warning": "warn", "INFO up": "info", "hello": ""} {
		if got := parseLogs(message+"\n", "web-1", false)[0].Level; got != want {
			t.Errorf("%q: level %q, want %q", message, got, want)
		}
	}
}
