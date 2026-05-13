package validation

import (
	"fmt"
	"net/url"
	"path"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
)

const (
	DefaultSegmentDuration = 10
	MinSegmentDuration     = 4
	MaxSegmentDuration     = 59
)

var (
	slugRe         = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)
	mountSegmentRe = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)
)

// ValidateUUID checks if the given string is a valid UUID.
func ValidateUUID(uid string) bool {
	_, err := uuid.Parse(strings.TrimSpace(uid))
	return err == nil
}

// ValidateStreamUID checks UUID or slug: [A-Za-z0-9._-]{1,64}.
func ValidateStreamUID(uid string) bool {
	uid = strings.TrimSpace(uid)
	if uid == "" {
		return false
	}
	if ValidateUUID(uid) {
		return true
	}
	if !slugRe.MatchString(uid) {
		return false
	}
	return uid != "." && uid != ".."
}

// ValidateInputURL checks supported input URL formats.
// Supported schemes: rtsp, rtsps, http, https.
func ValidateInputURL(raw string) bool {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	switch strings.ToLower(u.Scheme) {
	case "rtsp", "rtsps", "http", "https":
	default:
		return false
	}
	return u.Host != ""
}

// ValidateSegmentDuration checks duration boundaries.
func ValidateSegmentDuration(v int) bool {
	return v >= MinSegmentDuration && v <= MaxSegmentDuration
}

// ValidateOutputDir validates unix absolute path and deny-listed locations.
func ValidateOutputDir(raw string) (string, error) {
	p := strings.TrimSpace(raw)
	if p == "" {
		return "", fmt.Errorf("output_dir is required")
	}
	if strings.ContainsRune(p, '\\') {
		return "", fmt.Errorf("output_dir must be unix-style path")
	}
	if !strings.HasPrefix(p, "/") {
		return "", fmt.Errorf("output_dir must be absolute unix path")
	}
	for _, part := range strings.Split(p, "/") {
		if part == ".." {
			return "", fmt.Errorf("output_dir must not contain '..'")
		}
	}

	clean := path.Clean(p)
	if clean == "/" {
		return "", fmt.Errorf("output_dir '/' is not allowed")
	}
	if !strings.HasPrefix(clean, "/") {
		return "", fmt.Errorf("output_dir must be absolute unix path")
	}

	for _, deny := range []string{
		"/root", "/etc", "/bin", "/sbin", "/usr", "/lib", "/lib64",
		"/proc", "/sys", "/dev", "/run", "/boot", "/tmp",
	} {
		if hasPathPrefix(clean, deny) {
			return "", fmt.Errorf("output_dir points to restricted system path")
		}
	}
	for _, deny := range []string{
		"/var/lib", "/var/run", "/var/log", "/var/tmp", "/var/cache",
		"/var/spool", "/var/backups", "/var/lock",
	} {
		if hasPathPrefix(clean, deny) {
			return "", fmt.Errorf("output_dir points to restricted /var system path")
		}
	}

	return clean, nil
}

// NormalizeMountPath normalizes mount path into internal canonical form without leading slash.
func NormalizeMountPath(raw string) (string, error) {
	p := strings.TrimSpace(raw)
	if p == "" {
		return "", nil
	}
	if strings.ContainsRune(p, '\\') {
		return "", fmt.Errorf("mount path must be unix-style")
	}
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	for _, part := range strings.Split(p, "/") {
		if part == ".." {
			return "", fmt.Errorf("mount path must not contain '..'")
		}
	}

	clean := path.Clean(p)
	if clean == "/" {
		return "", fmt.Errorf("mount path '/' is not allowed")
	}
	if !strings.HasPrefix(clean, "/") {
		return "", fmt.Errorf("mount path must be absolute")
	}

	trimmed := strings.TrimPrefix(clean, "/")
	for _, seg := range strings.Split(trimmed, "/") {
		if seg == "" {
			return "", fmt.Errorf("mount path has empty segment")
		}
		if !mountSegmentRe.MatchString(seg) {
			return "", fmt.Errorf("mount path contains invalid characters")
		}
	}
	return trimmed, nil
}

// ValidateMountUniqueness ensures mount paths do not collide with existing map[path]=stream_uid.
func ValidateMountUniqueness(streamUID, mountPath, transcodeMountPath string, used map[string]string) error {
	check := func(p, field string) error {
		if p == "" {
			return nil
		}
		if owner, exists := used[p]; exists && owner != streamUID {
			return fmt.Errorf("%s conflicts with stream uid:%s", field, owner)
		}
		return nil
	}
	if err := check(mountPath, "mount_path"); err != nil {
		return err
	}
	if err := check(transcodeMountPath, "transcode_mount_path"); err != nil {
		return err
	}
	return nil
}

// NormalizeVideoCodec validates and normalizes video codec names.
func NormalizeVideoCodec(raw string) (string, error) {
	c := strings.ToLower(strings.TrimSpace(raw))
	switch c {
	case "":
		return "", nil
	case "h264", "avc":
		return "h264", nil
	case "h265", "hevc":
		return "h265", nil
	default:
		return "", fmt.Errorf("unsupported transcode_video_codec '%s'", raw)
	}
}

// NormalizeAudioCodec validates and normalizes audio codec names.
func NormalizeAudioCodec(raw string) (string, error) {
	c := strings.ToLower(strings.TrimSpace(raw))
	switch c {
	case "", "copy", "aac", "opus", "pcma", "pcm_alaw", "pcmu", "pcm_mulaw":
		return c, nil
	default:
		return "", fmt.Errorf("unsupported transcode_audio_codec '%s'", raw)
	}
}

func hasPathPrefix(full, prefix string) bool {
	return full == prefix || strings.HasPrefix(full, prefix+"/")
}

// ParseArchiveTime parses a time string in RFC3339, RFC3339Nano, or local datetime format.
// Handles URL-encoded "+" in timezone offsets (space instead of plus).
func ParseArchiveTime(raw string) (time.Time, error) {
	raw = strings.TrimSpace(raw)
	if strings.Contains(raw, " ") && strings.Count(raw, ":") >= 3 {
		raw = strings.Replace(raw, " ", "+", 1)
	}
	if t, err := time.Parse(time.RFC3339, raw); err == nil {
		return t, nil
	}
	if t, err := time.Parse(time.RFC3339Nano, raw); err == nil {
		return t, nil
	}
	return time.ParseInLocation("2006-01-02T15:04:05", raw, time.Local)
}
