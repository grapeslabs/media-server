package config

import "testing"

func TestParsePortRangeTokenSingle(t *testing.T) {
	got, err := parsePortRangeToken("554")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(got) != 1 || got[0] != 554 {
		t.Fatalf("unexpected ports: %+v", got)
	}
}

func TestParsePortRangeTokenRange(t *testing.T) {
	got, err := parsePortRangeToken("1000-1003")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	want := []int{1000, 1001, 1002, 1003}
	if len(got) != len(want) {
		t.Fatalf("unexpected len: got=%d want=%d", len(got), len(want))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("unexpected ports: got=%+v want=%+v", got, want)
		}
	}
}

func TestParsePortRangeTokenDocumentedRange(t *testing.T) {
	got, err := parsePortRangeToken("1000-11000")
	if err != nil {
		t.Fatalf("unexpected error for documented range: %v", err)
	}
	if len(got) != 10001 {
		t.Fatalf("unexpected len: got=%d want=%d", len(got), 10001)
	}
	if got[0] != 1000 || got[len(got)-1] != 11000 {
		t.Fatalf("unexpected boundaries: first=%d last=%d", got[0], got[len(got)-1])
	}
}

func TestParsePortRangeTokenInvalid(t *testing.T) {
	if _, err := parsePortRangeToken("11000-1000"); err == nil {
		t.Fatalf("expected error for reversed range")
	}
	if _, err := parsePortRangeToken("0-10"); err == nil {
		t.Fatalf("expected error for out-of-range values")
	}
}
