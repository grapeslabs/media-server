package config

import "testing"

func TestNormalizeRuntimeStreamConfigTrimsHotFields(t *testing.T) {
	sc := StreamConfig{
		StreamUID:             "  stream_uid  ",
		InputURL:              "  rtsp://example.local/stream  ",
		OutputDir:             "  /var/www/hls/stream  ",
		MountPath:             "  /camera/main  ",
		TranscodeMountPath:    "  /camera/trans  ",
		ArchiveOffloadBackend: "  s3-main  ",
		TranscodeVideoCodec:   "  h264  ",
		TranscodeAudioCodec:   "  aac  ",
	}

	NormalizeRuntimeStreamConfig(&sc)

	if sc.StreamUID != "stream_uid" {
		t.Fatalf("StreamUID = %q, want %q", sc.StreamUID, "stream_uid")
	}
	if sc.InputURL != "rtsp://example.local/stream" {
		t.Fatalf("InputURL = %q, want trimmed input URL", sc.InputURL)
	}
	if sc.OutputDir != "/var/www/hls/stream" {
		t.Fatalf("OutputDir = %q, want %q", sc.OutputDir, "/var/www/hls/stream")
	}
	if sc.MountPath != "camera/main" {
		t.Fatalf("MountPath = %q, want %q", sc.MountPath, "camera/main")
	}
	if sc.TranscodeMountPath != "camera/trans" {
		t.Fatalf("TranscodeMountPath = %q, want %q", sc.TranscodeMountPath, "camera/trans")
	}
	if sc.ArchiveOffloadBackend != "s3-main" {
		t.Fatalf("ArchiveOffloadBackend = %q, want %q", sc.ArchiveOffloadBackend, "s3-main")
	}
	if sc.TranscodeVideoCodec != "h264" {
		t.Fatalf("TranscodeVideoCodec = %q, want %q", sc.TranscodeVideoCodec, "h264")
	}
	if sc.TranscodeAudioCodec != "aac" {
		t.Fatalf("TranscodeAudioCodec = %q, want %q", sc.TranscodeAudioCodec, "aac")
	}
}

func TestNormalizedRuntimeStreamConfigReturnsCopy(t *testing.T) {
	original := StreamConfig{
		StreamUID: "  stream_copy  ",
	}
	normalized := NormalizedRuntimeStreamConfig(original)

	if original.StreamUID != "  stream_copy  " {
		t.Fatalf("original StreamUID changed: %q", original.StreamUID)
	}
	if normalized.StreamUID != "stream_copy" {
		t.Fatalf("normalized StreamUID = %q, want %q", normalized.StreamUID, "stream_copy")
	}
}
