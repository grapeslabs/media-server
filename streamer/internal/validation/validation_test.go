package validation

import "testing"

func TestValidateOutputDir(t *testing.T) {
	tests := []struct {
		name    string
		input   string
		want    string
		wantErr bool
	}{
		{name: "ok simple", input: "/var/www/media", want: "/var/www/media"},
		{name: "reject empty", input: "", wantErr: true},
		{name: "reject relative", input: "var/www/media", wantErr: true},
		{name: "reject windows slashes", input: `C:\media`, wantErr: true},
		{name: "reject root", input: "/", wantErr: true},
		{name: "reject dotdot", input: "/var/www/../media", wantErr: true},
		{name: "reject restricted tmp", input: "/tmp/media", wantErr: true},
		{name: "reject restricted varlib", input: "/var/lib/media", wantErr: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ValidateOutputDir(tc.input)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error for %q, got nil", tc.input)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error for %q: %v", tc.input, err)
			}
			if got != tc.want {
				t.Fatalf("expected %q, got %q", tc.want, got)
			}
		})
	}
}

func TestNormalizeMountPath(t *testing.T) {
	tests := []struct {
		name    string
		input   string
		want    string
		wantErr bool
	}{
		{name: "empty allowed", input: "", want: ""},
		{name: "with leading slash", input: "/cam/main", want: "cam/main"},
		{name: "without leading slash", input: "cam/main", want: "cam/main"},
		{name: "reject root", input: "/", wantErr: true},
		{name: "reject dotdot", input: "/cam/../..", wantErr: true},
		{name: "reject bad chars", input: "/cam/space name", wantErr: true},
		{name: "reject windows style", input: `\cam\main`, wantErr: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := NormalizeMountPath(tc.input)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error for %q", tc.input)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error for %q: %v", tc.input, err)
			}
			if got != tc.want {
				t.Fatalf("expected %q, got %q", tc.want, got)
			}
		})
	}
}

func TestValidateMountUniqueness(t *testing.T) {
	used := map[string]string{
		"live/main": "uid1",
		"live/sub":  "uid2",
	}

	if err := ValidateMountUniqueness("uid1", "live/main", "", used); err != nil {
		t.Fatalf("same owner should be allowed, got: %v", err)
	}

	if err := ValidateMountUniqueness("uid3", "live/main", "", used); err == nil {
		t.Fatal("expected conflict on mount_path")
	}

	if err := ValidateMountUniqueness("uid3", "", "live/sub", used); err == nil {
		t.Fatal("expected conflict on transcode_mount_path")
	}
}

func TestNormalizeVideoCodec(t *testing.T) {
	tests := []struct {
		input   string
		want    string
		wantErr bool
	}{
		{input: "", want: ""},
		{input: "h264", want: "h264"},
		{input: "AVC", want: "h264"},
		{input: "hevc", want: "h265"},
		{input: "H265", want: "h265"},
		{input: "vp9", wantErr: true},
	}

	for _, tc := range tests {
		got, err := NormalizeVideoCodec(tc.input)
		if tc.wantErr {
			if err == nil {
				t.Fatalf("expected error for %q", tc.input)
			}
			continue
		}
		if err != nil {
			t.Fatalf("unexpected error for %q: %v", tc.input, err)
		}
		if got != tc.want {
			t.Fatalf("expected %q, got %q", tc.want, got)
		}
	}
}

func TestNormalizeAudioCodec(t *testing.T) {
	tests := []struct {
		input   string
		want    string
		wantErr bool
	}{
		{input: "", want: ""},
		{input: "copy", want: "copy"},
		{input: "aac", want: "aac"},
		{input: "pcm_alaw", want: "pcm_alaw"},
		{input: "pcm_mulaw", want: "pcm_mulaw"},
		{input: "flac", wantErr: true},
	}

	for _, tc := range tests {
		got, err := NormalizeAudioCodec(tc.input)
		if tc.wantErr {
			if err == nil {
				t.Fatalf("expected error for %q", tc.input)
			}
			continue
		}
		if err != nil {
			t.Fatalf("unexpected error for %q: %v", tc.input, err)
		}
		if got != tc.want {
			t.Fatalf("expected %q, got %q", tc.want, got)
		}
	}
}

func TestValidateInputURLAndStreamUID(t *testing.T) {
	if !ValidateInputURL("rtsp://example.com/live") {
		t.Fatal("expected rtsp URL to be valid")
	}
	if !ValidateInputURL("https://example.com/live") {
		t.Fatal("expected https URL to be valid")
	}
	if ValidateInputURL("ftp://example.com/live") {
		t.Fatal("expected ftp URL to be invalid")
	}
	if ValidateInputURL("rtsp:///missing-host") {
		t.Fatal("expected host-less URL to be invalid")
	}

	if !ValidateStreamUID("stream_1-main") {
		t.Fatal("expected slug stream uid to be valid")
	}
	if !ValidateStreamUID("123e4567-e89b-12d3-a456-426614174000") {
		t.Fatal("expected UUID stream uid to be valid")
	}
	if ValidateStreamUID("../bad") {
		t.Fatal("expected invalid uid with path traversal")
	}
}
