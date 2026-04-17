package archivestorage

import (
	"strings"
	"testing"

	"videostream/internal/config"
)

func TestBuildWritableRemotesFromConfig(t *testing.T) {
	backends := []config.StorageBackendConfig{
		{
			Name:            "s3-primary",
			Type:            "s3",
			Endpoint:        "s3-primary.example.com",
			Bucket:          "archive-a",
			AccessKeyID:     "key",
			SecretAccessKey: "secret",
			Region:          "eu-central-1",
			Prefix:          "a",
			UseSSL:          true,
		},
		{
			Name:     "sftp-backup",
			Type:     "sftp",
			Host:     "sftp.example.com",
			Username: "archive-user",
			Password: "secret",
			BasePath: "archive",
		},
		{
			Name:            "s3-secondary",
			Type:            "s3",
			Endpoint:        "s3-secondary.example.com",
			Bucket:          "archive-b",
			AccessKeyID:     "key",
			SecretAccessKey: "secret",
			Region:          "eu-central-1",
			Prefix:          "b",
			UseSSL:          true,
		},
		{
			Name:     "ftp-third",
			Type:     "ftp",
			Host:     "ftp.example.com",
			Username: "archive-user",
			Password: "secret",
			BasePath: "archive",
		},
	}

	remotes, err := BuildWritableRemotesFromConfig(backends)
	if err != nil {
		t.Fatalf("BuildWritableRemotesFromConfig() error = %v", err)
	}
	if len(remotes) != 4 {
		t.Fatalf("BuildWritableRemotesFromConfig() len = %d, want 4", len(remotes))
	}
	if remotes[0].Name() != "s3-primary" || remotes[1].Name() != "sftp-backup" || remotes[2].Name() != "s3-secondary" || remotes[3].Name() != "ftp-third" {
		t.Fatalf("remote order = [%s, %s, %s, %s], want [s3-primary, sftp-backup, s3-secondary, ftp-third]", remotes[0].Name(), remotes[1].Name(), remotes[2].Name(), remotes[3].Name())
	}
}

func TestResolverStartupWiring(t *testing.T) {
	t.Run("invalid s3 config fails fast", func(t *testing.T) {
		_, err := BuildDefaultResolverFromConfig([]config.StorageBackendConfig{
			{
				Name:            "archive-s3",
				Type:            "s3",
				Endpoint:        "",
				Bucket:          "archive",
				AccessKeyID:     "key",
				SecretAccessKey: "secret",
			},
		})
		if err == nil {
			t.Fatal("BuildDefaultResolverFromConfig() expected error")
		}
		if !strings.Contains(strings.ToLower(err.Error()), "endpoint") {
			t.Fatalf("error = %q, expected endpoint validation context", err.Error())
		}
	})

	t.Run("invalid sftp config fails with index and name context", func(t *testing.T) {
		_, err := BuildDefaultResolverFromConfig([]config.StorageBackendConfig{
			{
				Name:            "archive-s3",
				Type:            "s3",
				Endpoint:        "s3.example.com",
				Bucket:          "archive",
				AccessKeyID:     "key",
				SecretAccessKey: "secret",
			},
			{
				Name:     "archive-sftp",
				Type:     "sftp",
				Username: "archive-user",
				Password: "secret",
			},
		})
		if err == nil {
			t.Fatal("BuildDefaultResolverFromConfig() expected error")
		}
		lowerErr := strings.ToLower(err.Error())
		if !strings.Contains(lowerErr, "storage_backends[2]") || !strings.Contains(lowerErr, "archive-sftp") {
			t.Fatalf("error = %q, expected backend index/name context", err.Error())
		}
		if !strings.Contains(lowerErr, "host") {
			t.Fatalf("error = %q, expected host validation context", err.Error())
		}
	})

	t.Run("invalid ftp config fails with index and name context", func(t *testing.T) {
		_, err := BuildDefaultResolverFromConfig([]config.StorageBackendConfig{
			{
				Name:            "archive-s3",
				Type:            "s3",
				Endpoint:        "s3.example.com",
				Bucket:          "archive",
				AccessKeyID:     "key",
				SecretAccessKey: "secret",
			},
			{
				Name:     "archive-ftp",
				Type:     "ftp",
				Host:     "ftp.example.com",
				Username: "",
				Password: "secret",
			},
		})
		if err == nil {
			t.Fatal("BuildDefaultResolverFromConfig() expected error")
		}
		lowerErr := strings.ToLower(err.Error())
		if !strings.Contains(lowerErr, "storage_backends[2]") || !strings.Contains(lowerErr, "archive-ftp") {
			t.Fatalf("error = %q, expected backend index/name context", err.Error())
		}
		if !strings.Contains(lowerErr, "username") {
			t.Fatalf("error = %q, expected username validation context", err.Error())
		}
	})

	t.Run("local backend remains first with s3/sftp/ftp remotes", func(t *testing.T) {
		resolver, err := BuildDefaultResolverFromConfig([]config.StorageBackendConfig{
			{
				Name:            "archive-s3-a",
				Type:            "s3",
				Endpoint:        "s3-a.example.com",
				Bucket:          "archive-a",
				AccessKeyID:     "key",
				SecretAccessKey: "secret",
				Prefix:          "a",
				UseSSL:          true,
			},
			{
				Name:     "archive-sftp",
				Type:     "sftp",
				Host:     "sftp.example.com",
				Username: "archive-user",
				Password: "secret",
				BasePath: "archive",
			},
			{
				Name:            "archive-s3-b",
				Type:            "s3",
				Endpoint:        "s3-b.example.com",
				Bucket:          "archive-b",
				AccessKeyID:     "key",
				SecretAccessKey: "secret",
				Prefix:          "b",
				UseSSL:          true,
			},
			{
				Name:     "archive-ftp",
				Type:     "ftp",
				Host:     "ftp.example.com",
				Username: "archive-user",
				Password: "secret",
				BasePath: "archive",
			},
		})
		if err != nil {
			t.Fatalf("BuildDefaultResolverFromConfig() error = %v", err)
		}
		if resolver.local == nil || resolver.local.Name() != "local" {
			t.Fatalf("resolver.local = %#v, want local backend", resolver.local)
		}
		if len(resolver.remotes) != 4 {
			t.Fatalf("resolver.remotes len = %d, want 4", len(resolver.remotes))
		}
		if resolver.remotes[0].Name() != "archive-s3-a" || resolver.remotes[1].Name() != "archive-sftp" || resolver.remotes[2].Name() != "archive-s3-b" || resolver.remotes[3].Name() != "archive-ftp" {
			t.Fatalf("resolver.remotes order = [%s, %s, %s, %s], want [archive-s3-a, archive-sftp, archive-s3-b, archive-ftp]", resolver.remotes[0].Name(), resolver.remotes[1].Name(), resolver.remotes[2].Name(), resolver.remotes[3].Name())
		}
	})

	t.Run("unsupported backend types are skipped", func(t *testing.T) {
		remotes, err := BuildWritableRemotesFromConfig([]config.StorageBackendConfig{
			{
				Name: "archive-gcs",
				Type: "gcs",
			},
			{
				Name:            "archive-s3",
				Type:            "s3",
				Endpoint:        "s3.example.com",
				Bucket:          "archive",
				AccessKeyID:     "key",
				SecretAccessKey: "secret",
			},
		})
		if err != nil {
			t.Fatalf("BuildWritableRemotesFromConfig() error = %v", err)
		}
		if len(remotes) != 1 {
			t.Fatalf("resolved remotes len = %d, want 1", len(remotes))
		}
		if remotes[0].Name() != "archive-s3" {
			t.Fatalf("resolved remotes[0] = %q, want %q", remotes[0].Name(), "archive-s3")
		}
	})
}
