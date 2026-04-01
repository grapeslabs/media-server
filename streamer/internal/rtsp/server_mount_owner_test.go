package rtsp

import (
	"testing"

	"github.com/bluenviron/gortsplib/v5"
)

func TestRemoveStreamIfMatchRequiresOwner(t *testing.T) {
	h := &ServerHandler{}
	s1 := &gortsplib.ServerStream{}
	s2 := &gortsplib.ServerStream{}

	h.AddStream("cam", s1, "uid-1")
	if got := h.StreamCount(); got != 1 {
		t.Fatalf("expected stream count 1, got %d", got)
	}

	if removed := h.RemoveStreamIfMatch("cam", s2); removed {
		t.Fatal("must not remove stream when owner does not match")
	}
	if got := h.StreamCount(); got != 1 {
		t.Fatalf("stream must remain mounted, got count=%d", got)
	}

	if removed := h.RemoveStreamIfMatch("cam", s1); !removed {
		t.Fatal("expected remove by matching owner")
	}
	if got := h.StreamCount(); got != 0 {
		t.Fatalf("expected stream count 0 after remove, got %d", got)
	}
}

func TestRemoveStreamIfMatchWithNilOwnerRemovesCurrent(t *testing.T) {
	h := &ServerHandler{}
	s := &gortsplib.ServerStream{}

	h.AddStream("cam", s, "uid-1")
	if removed := h.RemoveStreamIfMatch("cam", nil); !removed {
		t.Fatal("expected remove with nil owner to remove current mapping")
	}
	if got := h.StreamCount(); got != 0 {
		t.Fatalf("expected stream count 0 after remove, got %d", got)
	}
}
