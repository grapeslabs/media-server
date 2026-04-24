package packet

import "testing"

func TestVideoSignaturesDifferentForTransitionIgnoresUnknownProfileJitter(t *testing.T) {
	if videoSignaturesDifferentForTransition("v:173:2560:1440", "v:173:2560:1440:1") {
		t.Fatalf("unknown->known profile jitter must be treated as equivalent video signature")
	}
	if videoSignaturesDifferentForTransition("v:173:2560:1440:1", "v:173:2560:1440") {
		t.Fatalf("known->unknown profile jitter must be treated as equivalent video signature")
	}
}

func TestVideoSignaturesDifferentForTransitionDetectsRealFormatChange(t *testing.T) {
	if !videoSignaturesDifferentForTransition("v:173:2560:1440:1", "v:173:2560:1440:2") {
		t.Fatalf("profile change with known profiles must be treated as format change")
	}
	if !videoSignaturesDifferentForTransition("v:173:2560:1440:1", "v:173:1920:1080:1") {
		t.Fatalf("geometry change must be treated as format change")
	}
	if !videoSignaturesDifferentForTransition("v:173:2560:1440:1", "v:27:2560:1440:1") {
		t.Fatalf("codec change must be treated as format change")
	}
}
