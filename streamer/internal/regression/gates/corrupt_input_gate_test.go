package gates

import (
	"reflect"
	"strings"
	"testing"
)

func TestForbiddenCorruptInputSignatures(t *testing.T) {
	t.Parallel()

	want := []string{
		"Packet corrupt (stream = 0",
		"corrupt input packet in stream 0",
	}
	if got := ForbiddenCorruptInputSignatures(); !reflect.DeepEqual(got, want) {
		t.Fatalf("ForbiddenCorruptInputSignatures()=%v want=%v", got, want)
	}
}

func TestFindForbiddenCorruptInputMatches(t *testing.T) {
	t.Parallel()

	stderr := strings.Join([]string{
		"some unrelated stderr line",
		"Packet corrupt (stream = 0, dts = 123, pts = 123)",
		"more unrelated stderr",
		"corrupt input packet in stream 0",
		"Packet corrupt (stream = 0, dts = 456, pts = 456)",
	}, "\n")

	want := []string{
		"Packet corrupt (stream = 0",
		"corrupt input packet in stream 0",
	}
	if got := FindForbiddenCorruptInputMatches(stderr); !reflect.DeepEqual(got, want) {
		t.Fatalf("FindForbiddenCorruptInputMatches()=%v want=%v", got, want)
	}
}

func TestEnforceNoCorruptInputSignatures(t *testing.T) {
	t.Parallel()

	clean := "stderr without forbidden signatures"
	if err := EnforceNoCorruptInputSignatures(clean); err != nil {
		t.Fatalf("EnforceNoCorruptInputSignatures(clean) err=%v", err)
	}

	dirty := "corrupt input packet in stream 0"
	err := EnforceNoCorruptInputSignatures(dirty)
	if err == nil {
		t.Fatalf("EnforceNoCorruptInputSignatures(dirty) err=nil")
	}
	if !strings.Contains(err.Error(), "corrupt input packet in stream 0") {
		t.Fatalf("EnforceNoCorruptInputSignatures(dirty) missing matched substring: %q", err.Error())
	}
}
