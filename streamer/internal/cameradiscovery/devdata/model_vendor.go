package devdata

import (
	"net/url"
	"strings"
)

// NormalizeModelHint canonicalizes model strings from mixed probe sources.
func NormalizeModelHint(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if decoded, err := url.QueryUnescape(s); err == nil && strings.TrimSpace(decoded) != "" {
		s = decoded
	}
	s = strings.ToLower(strings.TrimSpace(s))
	if s == "" {
		return ""
	}
	return strings.Join(strings.Fields(s), " ")
}

// VendorFromModel infers vendor from strong model signatures.
func VendorFromModel(model string) string {
	m := NormalizeModelHint(model)
	if m == "" {
		return ""
	}
	token := modelToken(m)
	switch {
	case strings.HasPrefix(token, "tc-c"),
		strings.HasPrefix(token, "tc-r"),
		strings.HasPrefix(token, "tc-n"),
		strings.Contains(m, "tiandy"):
		return "tiandy"
	case strings.HasPrefix(token, "ds-2"),
		strings.Contains(m, "hiwatch"),
		strings.Contains(m, "iflow"),
		strings.Contains(m, "i-flow"),
		strings.Contains(m, "hikvision"),
		strings.Contains(m, "haikang"):
		return "hikvision"
	case strings.HasPrefix(token, "ipc-h"),
		strings.HasPrefix(token, "dh-"),
		strings.Contains(m, "ez-ip"),
		strings.Contains(m, "dahua"),
		strings.Contains(m, "dhip"):
		return "dahua"
	case strings.HasPrefix(token, "rlc-"),
		strings.Contains(m, "reolink"):
		return "reolink"
	case strings.Contains(m, "uniview"),
		strings.Contains(m, " unv"):
		return "uniview"
	case strings.Contains(m, "wisenet"),
		strings.Contains(m, "hanwha"):
		return "hanwha"
	case strings.Contains(m, "milesight"):
		return "milesight"
	case strings.HasPrefix(token, "mjsxj"),
		strings.HasPrefix(token, "cmsxj"),
		strings.Contains(m, "xiaomi"),
		strings.Contains(m, "mijia"),
		strings.Contains(m, "chuangmi"),
		strings.Contains(m, "imilab"),
		strings.Contains(m, "imi lab"):
		return "xiaomi"
	case strings.Contains(m, "aqara"),
		strings.Contains(m, "lumi united"):
		return "aqara"
	case strings.Contains(m, "botslab"):
		return "botslab"
	}
	return ""
}

func modelToken(model string) string {
	if model == "" {
		return ""
	}
	for i, r := range model {
		switch r {
		case ' ', '/', '\\', ':', '?', '&', ';', '(', ')', '[', ']', '{', '}', ',':
			if i == 0 {
				return ""
			}
			return model[:i]
		}
	}
	return model
}
