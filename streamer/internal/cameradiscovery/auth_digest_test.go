package cameradiscovery

import (
	"strings"
	"testing"
)

func TestParseDigestChallenge(t *testing.T) {
	header := `Digest realm="IP Camera", nonce="abc123", qop="auth", opaque="xyz", algorithm=MD5`
	ch, ok := parseDigestChallenge(header)
	if !ok {
		t.Fatalf("expected digest challenge to parse")
	}
	if ch.Realm != "IP Camera" || ch.Nonce != "abc123" || ch.Qop != "auth" {
		t.Fatalf("unexpected parsed challenge: %#v", ch)
	}
}

func TestBuildDigestAuthHeader(t *testing.T) {
	ch := digestChallenge{
		Realm:     "IP Camera",
		Nonce:     "abc123",
		Qop:       "auth",
		Algorithm: "MD5",
	}
	auth := buildDigestAuthHeader("GET", "/snapshot.jpg", CameraCredential{
		Username: "admin",
		Password: "admin",
	}, ch)
	if !strings.Contains(auth, `Digest username="admin"`) {
		t.Fatalf("unexpected digest auth header: %q", auth)
	}
	if !strings.Contains(auth, `uri="/snapshot.jpg"`) {
		t.Fatalf("expected uri in digest auth header: %q", auth)
	}
	if !strings.Contains(auth, `response="`) {
		t.Fatalf("expected response in digest auth header: %q", auth)
	}
}
