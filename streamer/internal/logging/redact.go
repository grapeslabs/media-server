package logging

import (
	"net/url"
	"strings"
)

const redactedCredentialToken = "redacted"

// RedactURLCredentials masks userinfo in URLs so logs and errors do not leak secrets.
func RedactURLCredentials(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}

	parsed, err := url.Parse(trimmed)
	if err != nil {
		return redactURLCredentialsByDelimiter(trimmed)
	}
	if parsed.User == nil {
		return trimmed
	}

	if _, hasPassword := parsed.User.Password(); hasPassword {
		parsed.User = url.UserPassword(redactedCredentialToken, redactedCredentialToken)
	} else {
		parsed.User = url.User(redactedCredentialToken)
	}
	return parsed.String()
}

func redactURLCredentialsByDelimiter(raw string) string {
	at := strings.LastIndex(raw, "@")
	if at <= 0 {
		return raw
	}
	schemeEnd := strings.Index(raw, "://")
	if schemeEnd < 0 || schemeEnd+3 >= at {
		return raw
	}
	return raw[:schemeEnd+3] + redactedCredentialToken + ":" + redactedCredentialToken + raw[at:]
}
