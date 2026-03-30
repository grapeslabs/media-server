package cameradiscovery

import (
	"crypto/md5" //nolint:gosec
	"encoding/hex"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"time"
)

type digestChallenge struct {
	Realm     string
	Nonce     string
	Qop       string
	Opaque    string
	Algorithm string
}

var digestNonceCounter uint32

func buildBasicAuthHeader(cred CameraCredential) string {
	req, _ := http.NewRequest(http.MethodGet, "http://localhost/", nil)
	req.SetBasicAuth(cred.Username, cred.Password)
	return req.Header.Get("Authorization")
}

func parseDigestChallenge(wwwAuthHeader string) (digestChallenge, bool) {
	raw := strings.TrimSpace(wwwAuthHeader)
	if raw == "" {
		return digestChallenge{}, false
	}
	lower := strings.ToLower(raw)
	start := strings.Index(lower, "digest ")
	if start == -1 {
		return digestChallenge{}, false
	}
	raw = strings.TrimSpace(raw[start+len("digest "):])
	if raw == "" {
		return digestChallenge{}, false
	}

	parts := splitDigestParts(raw)
	ch := digestChallenge{}
	for _, part := range parts {
		i := strings.Index(part, "=")
		if i <= 0 {
			continue
		}
		key := strings.ToLower(strings.TrimSpace(part[:i]))
		val := strings.TrimSpace(part[i+1:])
		val = strings.Trim(val, "\"")
		switch key {
		case "realm":
			ch.Realm = val
		case "nonce":
			ch.Nonce = val
		case "qop":
			if strings.Contains(strings.ToLower(val), "auth") {
				ch.Qop = "auth"
			}
		case "opaque":
			ch.Opaque = val
		case "algorithm":
			ch.Algorithm = strings.ToUpper(val)
		}
	}
	if ch.Realm == "" || ch.Nonce == "" {
		return digestChallenge{}, false
	}
	if ch.Algorithm == "" {
		ch.Algorithm = "MD5"
	}
	return ch, true
}

func buildDigestAuthHeader(method string, uri string, cred CameraCredential, ch digestChallenge) string {
	m := strings.ToUpper(strings.TrimSpace(method))
	if m == "" {
		m = http.MethodGet
	}
	u := strings.TrimSpace(uri)
	if u == "" {
		u = "/"
	}
	if !strings.HasPrefix(u, "/") && !strings.Contains(u, "://") {
		u = "/" + u
	}
	username := strings.TrimSpace(cred.Username)
	password := cred.Password
	nc := atomic.AddUint32(&digestNonceCounter, 1)
	ncVal := fmt.Sprintf("%08x", nc)
	cnonce := md5Hex(fmt.Sprintf("%d:%s:%s", time.Now().UnixNano(), username, ch.Nonce))

	ha1 := md5Hex(username + ":" + ch.Realm + ":" + password)
	algorithm := strings.ToUpper(strings.TrimSpace(ch.Algorithm))
	if algorithm == "MD5-SESS" {
		ha1 = md5Hex(ha1 + ":" + ch.Nonce + ":" + cnonce)
	}
	ha2 := md5Hex(m + ":" + u)

	response := ""
	if ch.Qop != "" {
		response = md5Hex(ha1 + ":" + ch.Nonce + ":" + ncVal + ":" + cnonce + ":" + ch.Qop + ":" + ha2)
	} else {
		response = md5Hex(ha1 + ":" + ch.Nonce + ":" + ha2)
	}

	parts := []string{
		fmt.Sprintf(`Digest username="%s"`, username),
		fmt.Sprintf(`realm="%s"`, ch.Realm),
		fmt.Sprintf(`nonce="%s"`, ch.Nonce),
		fmt.Sprintf(`uri="%s"`, u),
		fmt.Sprintf(`response="%s"`, response),
	}
	if ch.Algorithm != "" {
		parts = append(parts, fmt.Sprintf(`algorithm=%s`, ch.Algorithm))
	}
	if ch.Opaque != "" {
		parts = append(parts, fmt.Sprintf(`opaque="%s"`, ch.Opaque))
	}
	if ch.Qop != "" {
		parts = append(parts,
			fmt.Sprintf(`qop=%s`, ch.Qop),
			fmt.Sprintf(`nc=%s`, ncVal),
			fmt.Sprintf(`cnonce="%s"`, cnonce),
		)
	}
	return strings.Join(parts, ", ")
}

func md5Hex(v string) string {
	sum := md5.Sum([]byte(v)) //nolint:gosec
	return hex.EncodeToString(sum[:])
}

func splitDigestParts(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	parts := make([]string, 0, 8)
	var b strings.Builder
	inQuotes := false
	for _, r := range raw {
		switch r {
		case '"':
			inQuotes = !inQuotes
			b.WriteRune(r)
		case ',':
			if inQuotes {
				b.WriteRune(r)
				continue
			}
			part := strings.TrimSpace(b.String())
			if part != "" {
				parts = append(parts, part)
			}
			b.Reset()
		default:
			b.WriteRune(r)
		}
	}
	last := strings.TrimSpace(b.String())
	if last != "" {
		parts = append(parts, last)
	}
	return parts
}
