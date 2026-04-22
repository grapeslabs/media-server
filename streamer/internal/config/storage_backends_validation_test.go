package config

import (
	"strings"
	"testing"
)

func TestStorageBackendsRejectMissingRequiredFields(t *testing.T) {
	tests := []struct {
		name    string
		entry   decodedStorageBackend
		wantErr string
	}{
		{
			name: "s3_missing_bucket",
			entry: decodedStorageBackend{
				HumanIdx: 1,
				Raw: rawStorageBackendConfig{
					Name:            "s3-main",
					Type:            "s3",
					Endpoint:        "s3.example.com",
					AccessKeyID:     "key",
					SecretAccessKey: "secret",
				},
				Keys: keySet("name", "type", "endpoint", "access_key_id", "secret_access_key"),
			},
			wantErr: "bucket is required for type 's3'",
		},
		{
			name: "sftp_missing_auth",
			entry: decodedStorageBackend{
				HumanIdx: 1,
				Raw: rawStorageBackendConfig{
					Name:     "sftp-main",
					Type:     "sftp",
					Host:     "sftp.example.com",
					Username: "user",
					BasePath: "/archive",
				},
				Keys: keySet("name", "type", "host", "username", "base_path"),
			},
			wantErr: "exactly one of password/key_path is required for type 'sftp'",
		},
		{
			name: "ftp_missing_password",
			entry: decodedStorageBackend{
				HumanIdx: 1,
				Raw: rawStorageBackendConfig{
					Name:     "ftp-main",
					Type:     "ftp",
					Host:     "ftp.example.com",
					Username: "user",
					BasePath: "/archive",
				},
				Keys: keySet("name", "type", "host", "username", "base_path"),
			},
			wantErr: "password is required for type 'ftp'",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := validateStorageBackends([]decodedStorageBackend{tc.entry})
			if err == nil {
				t.Fatalf("expected error, got nil")
			}
			if !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("unexpected error: %v", err)
			}
		})
	}
}

func TestStorageBackendsRejectCrossTypeKeyLeakage(t *testing.T) {
	_, err := validateStorageBackends([]decodedStorageBackend{
		{
			HumanIdx: 1,
			Raw: rawStorageBackendConfig{
				Name:     "ftp-main",
				Type:     "ftp",
				Host:     "ftp.example.com",
				Username: "user",
				Password: "pass",
				Bucket:   "should-not-be-here",
			},
			Keys: keySet("name", "type", "host", "username", "password", "bucket"),
		},
	})
	if err == nil {
		t.Fatalf("expected error, got nil")
	}
	if !strings.Contains(err.Error(), "key 'bucket' is not allowed for type 'ftp'") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestStorageBackendsRejectDuplicateNames(t *testing.T) {
	_, err := validateStorageBackends([]decodedStorageBackend{
		{
			HumanIdx: 1,
			Raw: rawStorageBackendConfig{
				Name:            "same",
				Type:            "s3",
				Endpoint:        "s3.example.com",
				Bucket:          "bucket",
				AccessKeyID:     "key",
				SecretAccessKey: "secret",
			},
			Keys: keySet("name", "type", "endpoint", "bucket", "access_key_id", "secret_access_key"),
		},
		{
			HumanIdx: 2,
			Raw: rawStorageBackendConfig{
				Name:     "same",
				Type:     "ftp",
				Host:     "ftp.example.com",
				Username: "user",
				Password: "pass",
				BasePath: "/archive",
			},
			Keys: keySet("name", "type", "host", "username", "password", "base_path"),
		},
	})
	if err == nil {
		t.Fatalf("expected error, got nil")
	}
	if !strings.Contains(err.Error(), "duplicate backend name 'same'") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestStorageBackendsRejectReservedLocalName(t *testing.T) {
	_, err := validateStorageBackends([]decodedStorageBackend{
		{
			HumanIdx: 1,
			Raw: rawStorageBackendConfig{
				Name:            "_local",
				Type:            "s3",
				Endpoint:        "s3.example.com",
				Bucket:          "bucket",
				AccessKeyID:     "key",
				SecretAccessKey: "secret",
			},
			Keys: keySet("name", "type", "endpoint", "bucket", "access_key_id", "secret_access_key"),
		},
	})
	if err == nil {
		t.Fatalf("expected error, got nil")
	}
	if !strings.Contains(err.Error(), "is reserved") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestStorageBackendsRejectInvalidMaxConcurrentUploads(t *testing.T) {
	max := 0
	_, err := validateStorageBackends([]decodedStorageBackend{
		{
			HumanIdx: 1,
			Raw: rawStorageBackendConfig{
				Name:                 "s3-main",
				Type:                 "s3",
				Endpoint:             "s3.example.com",
				Bucket:               "bucket",
				AccessKeyID:          "key",
				SecretAccessKey:      "secret",
				MaxConcurrentUploads: &max,
			},
			Keys: keySet("name", "type", "endpoint", "bucket", "access_key_id", "secret_access_key", "max_concurrent_uploads"),
		},
	})
	if err == nil {
		t.Fatalf("expected error, got nil")
	}
	if !strings.Contains(err.Error(), "max_concurrent_uploads must be > 0") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestStorageBackendsSFTPRejectsConflictingHostKeyOptions(t *testing.T) {
	_, err := validateStorageBackends([]decodedStorageBackend{
		{
			HumanIdx: 1,
			Raw: rawStorageBackendConfig{
				Name:           "sftp-main",
				Type:           "sftp",
				Host:           "sftp.example.com",
				Username:       "user",
				Password:       "secret",
				BasePath:       "/archive",
				KnownHostsPath: "/etc/ssh/known_hosts",
				HostKeySHA256:  "SHA256:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA",
			},
			Keys: keySet("name", "type", "host", "username", "password", "base_path", "known_hosts_path", "host_key_sha256"),
		},
	})
	if err == nil {
		t.Fatalf("expected error, got nil")
	}
	if !strings.Contains(err.Error(), "exactly one of known_hosts_path/host_key_sha256 may be set for type 'sftp'") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestStorageBackendsSFTPRejectsInvalidHostKeySHA256(t *testing.T) {
	_, err := validateStorageBackends([]decodedStorageBackend{
		{
			HumanIdx: 1,
			Raw: rawStorageBackendConfig{
				Name:          "sftp-main",
				Type:          "sftp",
				Host:          "sftp.example.com",
				Username:      "user",
				Password:      "secret",
				BasePath:      "/archive",
				HostKeySHA256: "sha256:bad-format",
			},
			Keys: keySet("name", "type", "host", "username", "password", "base_path", "host_key_sha256"),
		},
	})
	if err == nil {
		t.Fatalf("expected error, got nil")
	}
	if !strings.Contains(err.Error(), "host_key_sha256 must be in format 'SHA256:<base64>' for type 'sftp'") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestStorageBackendsSFTPAcceptsHostKeyPinningOptions(t *testing.T) {
	tests := []decodedStorageBackend{
		{
			HumanIdx: 1,
			Raw: rawStorageBackendConfig{
				Name:          "sftp-main",
				Type:          "sftp",
				Host:          "sftp.example.com",
				Username:      "user",
				Password:      "secret",
				BasePath:      "/archive",
				HostKeySHA256: "SHA256:47DEQpj8HBSa+/TImW+5JCeuQeRkm5NMpJWZG3hSuFU",
			},
			Keys: keySet("name", "type", "host", "username", "password", "base_path", "host_key_sha256"),
		},
		{
			HumanIdx: 2,
			Raw: rawStorageBackendConfig{
				Name:           "sftp-known-hosts",
				Type:           "sftp",
				Host:           "sftp.example.com",
				Username:       "user",
				Password:       "secret",
				BasePath:       "/archive",
				KnownHostsPath: "/etc/ssh/known_hosts",
			},
			Keys: keySet("name", "type", "host", "username", "password", "base_path", "known_hosts_path"),
		},
	}

	backends, err := validateStorageBackends(tests)
	if err != nil {
		t.Fatalf("expected nil error, got: %v", err)
	}
	if len(backends) != 2 {
		t.Fatalf("backends = %d, want 2", len(backends))
	}
}

func TestStreamOffloadValidationDefaultsLocalOnlyWhenBackendEmpty(t *testing.T) {
	streams := []StreamConfig{
		{
			StreamUID:                  "cam-1",
			ArchiveOffloadBackend:      " ",
			ArchiveLocalRetentionHours: 0,
		},
	}
	if err := validateStreamOffloadConfig(streams, nil); err != nil {
		t.Fatalf("expected nil error, got: %v", err)
	}
	if streams[0].ArchiveOffloadBackend != "" {
		t.Fatalf("expected trimmed empty offload backend, got %q", streams[0].ArchiveOffloadBackend)
	}
}

func TestStreamOffloadValidationRejectsUnknownBackend(t *testing.T) {
	streams := []StreamConfig{
		{
			StreamUID:                  "cam-1",
			ArchiveOffloadBackend:      "missing",
			ArchiveLocalRetentionHours: 1,
		},
	}
	backends := []StorageBackendConfig{
		{Name: "archive"},
	}
	err := validateStreamOffloadConfig(streams, backends)
	if err == nil {
		t.Fatalf("expected error, got nil")
	}
	if !strings.Contains(err.Error(), "is not defined in storage_backends") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestStreamOffloadValidationRejectsNegativeRetention(t *testing.T) {
	streams := []StreamConfig{
		{
			StreamUID:                  "cam-1",
			ArchiveOffloadBackend:      "",
			ArchiveLocalRetentionHours: -1,
		},
	}
	err := validateStreamOffloadConfig(streams, nil)
	if err == nil {
		t.Fatalf("expected error, got nil")
	}
	if !strings.Contains(err.Error(), "archive_local_retention_hours must be >= 0") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestStreamOffloadValidationRejectsDuplicateOutputDir(t *testing.T) {
	streams := []StreamConfig{
		{
			StreamUID:                  "cam-1",
			EnableHLS:                  true,
			OutputDir:                  "/var/www/hls/shared",
			ArchiveOffloadBackend:      "",
			ArchiveLocalRetentionHours: 0,
		},
		{
			StreamUID:                  "cam-2",
			EnableHLS:                  true,
			OutputDir:                  "/var/www/hls/shared",
			ArchiveOffloadBackend:      "",
			ArchiveLocalRetentionHours: 0,
		},
	}
	err := validateStreamOffloadConfig(streams, nil)
	if err == nil {
		t.Fatalf("expected error, got nil")
	}
	if !strings.Contains(err.Error(), "output_dir") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func keySet(keys ...string) map[string]struct{} {
	out := make(map[string]struct{}, len(keys))
	for _, key := range keys {
		out[key] = struct{}{}
	}
	return out
}
