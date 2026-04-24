package archivestorage

import (
	"bytes"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"io"
	"net"
	"os"
	"path"
	"strings"
	"testing"
	"time"

	"videostream/internal/config"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

func TestSFTPBackendConstructor(t *testing.T) {
	base := config.StorageBackendConfig{
		Name:     "archive-sftp",
		Type:     "sftp",
		Host:     "sftp.example.com",
		Username: "archive-user",
		Password: "secret",
		BasePath: " /archive//segments/ ",
	}

	t.Run("rejects invalid config", func(t *testing.T) {
		cases := []struct {
			name        string
			override    func(*config.StorageBackendConfig)
			wantErrPart string
		}{
			{
				name: "non sftp type",
				override: func(cfg *config.StorageBackendConfig) {
					cfg.Type = "s3"
				},
				wantErrPart: "type",
			},
			{
				name: "missing host",
				override: func(cfg *config.StorageBackendConfig) {
					cfg.Host = " "
				},
				wantErrPart: "host",
			},
			{
				name: "missing username",
				override: func(cfg *config.StorageBackendConfig) {
					cfg.Username = ""
				},
				wantErrPart: "username",
			},
			{
				name: "missing both password and key path",
				override: func(cfg *config.StorageBackendConfig) {
					cfg.Password = ""
					cfg.KeyPath = ""
				},
				wantErrPart: "password",
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				cfg := base
				tc.override(&cfg)
				if _, err := NewSFTPBackendFromConfig(cfg); err == nil {
					t.Fatalf("NewSFTPBackendFromConfig() expected error")
				} else if !strings.Contains(strings.ToLower(err.Error()), strings.ToLower(tc.wantErrPart)) {
					t.Fatalf("error = %q, expected substring %q", err.Error(), tc.wantErrPart)
				}
			})
		}
	})

	t.Run("supports password auth and deterministic defaults", func(t *testing.T) {
		backend, err := NewSFTPBackendFromConfig(base)
		if err != nil {
			t.Fatalf("NewSFTPBackendFromConfig() error = %v", err)
		}
		if backend.port != defaultSFTPPort {
			t.Fatalf("backend.port = %d, want %d", backend.port, defaultSFTPPort)
		}
		if backend.basePath != "archive/segments" {
			t.Fatalf("backend.basePath = %q, want %q", backend.basePath, "archive/segments")
		}
		if backend.sshConfig == nil || len(backend.sshConfig.Auth) != 1 {
			t.Fatalf("auth methods = %d, want 1", len(backend.sshConfig.Auth))
		}
		if backend.sessionPool != nil {
			t.Fatalf("session pool must be nil when max_concurrent_uploads is unset")
		}
	})

	t.Run("supports private-key auth with password fallback", func(t *testing.T) {
		privateKeyPath := writeTestPrivateKey(t)
		cfg := base
		cfg.Password = "backup-password"
		cfg.KeyPath = privateKeyPath
		cfg.Port = 22022
		cfg.BasePath = "archive"
		cfg.MaxConcurrentUploads = 3

		backend, err := NewSFTPBackendFromConfig(cfg)
		if err != nil {
			t.Fatalf("NewSFTPBackendFromConfig() error = %v", err)
		}
		if backend.port != 22022 {
			t.Fatalf("backend.port = %d, want 22022", backend.port)
		}
		if backend.basePath != "archive" {
			t.Fatalf("backend.basePath = %q, want %q", backend.basePath, "archive")
		}
		if backend.sshConfig == nil || len(backend.sshConfig.Auth) != 2 {
			t.Fatalf("auth methods = %d, want 2", len(backend.sshConfig.Auth))
		}
		if cap(backend.sessionPool) != 3 {
			t.Fatalf("session pool cap = %d, want %d", cap(backend.sessionPool), 3)
		}
	})
}

func TestSFTPBackendHostKeyCallbacks(t *testing.T) {
	base := config.StorageBackendConfig{
		Name:     "archive-sftp",
		Type:     "sftp",
		Host:     "sftp.example.com",
		Username: "archive-user",
		Password: "secret",
		BasePath: "archive",
	}
	primaryKey := newTestSSHPublicKey(t)
	otherKey := newTestSSHPublicKey(t)
	remote := &net.TCPAddr{IP: net.ParseIP("127.0.0.1"), Port: defaultSFTPPort}

	t.Run("host_key_sha256 pinning", func(t *testing.T) {
		cfg := base
		cfg.HostKeySHA256 = ssh.FingerprintSHA256(primaryKey)

		backend, err := NewSFTPBackendFromConfig(cfg)
		if err != nil {
			t.Fatalf("NewSFTPBackendFromConfig() error = %v", err)
		}

		if err := backend.sshConfig.HostKeyCallback("sftp.example.com:22", remote, primaryKey); err != nil {
			t.Fatalf("HostKeyCallback() match error = %v", err)
		}
		err = backend.sshConfig.HostKeyCallback("sftp.example.com:22", remote, otherKey)
		if err == nil {
			t.Fatal("HostKeyCallback() mismatch expected error")
		}
		if !strings.Contains(err.Error(), "mismatch") {
			t.Fatalf("HostKeyCallback() mismatch error = %v", err)
		}
	})

	t.Run("known_hosts verification", func(t *testing.T) {
		knownHostsPath := path.Join(t.TempDir(), "known_hosts")
		entry := knownhosts.Line([]string{"sftp.example.com"}, primaryKey)
		if err := os.WriteFile(knownHostsPath, []byte(entry+"\n"), 0o600); err != nil {
			t.Fatalf("os.WriteFile() error = %v", err)
		}

		cfg := base
		cfg.KnownHostsPath = knownHostsPath

		backend, err := NewSFTPBackendFromConfig(cfg)
		if err != nil {
			t.Fatalf("NewSFTPBackendFromConfig() error = %v", err)
		}
		if err := backend.sshConfig.HostKeyCallback("sftp.example.com:22", remote, primaryKey); err != nil {
			t.Fatalf("HostKeyCallback() known_hosts match error = %v", err)
		}
		err = backend.sshConfig.HostKeyCallback("sftp.example.com:22", remote, otherKey)
		if err == nil {
			t.Fatal("HostKeyCallback() mismatch expected error")
		}
	})

	t.Run("insecure fallback without host key options", func(t *testing.T) {
		backend, err := NewSFTPBackendFromConfig(base)
		if err != nil {
			t.Fatalf("NewSFTPBackendFromConfig() error = %v", err)
		}
		if err := backend.sshConfig.HostKeyCallback("sftp.example.com:22", remote, primaryKey); err != nil {
			t.Fatalf("HostKeyCallback() fallback error = %v", err)
		}
	})
}

func TestSFTPBackendSessionPoolReusesHealthySession(t *testing.T) {
	factoryCalls := 0
	client := &fakeSFTPClient{
		files: map[string][]byte{
			"archive/segment.ts": []byte("payload"),
		},
	}

	backend, err := newSFTPBackendFromConfigWithSessionFactory(config.StorageBackendConfig{
		Name:                 "archive-sftp",
		Type:                 "sftp",
		Host:                 "sftp.example.com",
		Username:             "archive-user",
		Password:             "secret",
		BasePath:             "archive",
		MaxConcurrentUploads: 1,
	}, func() (sftpClient, func(), error) {
		factoryCalls++
		return client, func() {}, nil
	})
	if err != nil {
		t.Fatalf("newSFTPBackendFromConfigWithSessionFactory() error = %v", err)
	}

	for i := 0; i < 2; i++ {
		if _, err := backend.Open(nil, ObjectRef{ObjectKey: "segment.ts"}); err != nil {
			t.Fatalf("Open() call %d error = %v", i+1, err)
		}
	}

	if factoryCalls != 1 {
		t.Fatalf("session factory calls = %d, want 1", factoryCalls)
	}
}

func TestSFTPBackendSessionPoolDropsRetryableFailures(t *testing.T) {
	factoryCalls := 0
	backend, err := newSFTPBackendFromConfigWithSessionFactory(config.StorageBackendConfig{
		Name:                 "archive-sftp",
		Type:                 "sftp",
		Host:                 "sftp.example.com",
		Username:             "archive-user",
		Password:             "secret",
		BasePath:             "archive",
		MaxConcurrentUploads: 1,
	}, func() (sftpClient, func(), error) {
		factoryCalls++
		if factoryCalls == 1 {
			return &fakeSFTPClient{
				openErrByPath: map[string]error{
					"archive/segment.ts": &testNetError{msg: "timeout", timeout: true},
				},
			}, func() {}, nil
		}
		return &fakeSFTPClient{
			files: map[string][]byte{
				"archive/segment.ts": []byte("payload"),
			},
		}, func() {}, nil
	})
	if err != nil {
		t.Fatalf("newSFTPBackendFromConfigWithSessionFactory() error = %v", err)
	}

	if _, err := backend.Open(nil, ObjectRef{ObjectKey: "segment.ts"}); err == nil {
		t.Fatal("Open() first call expected error")
	}
	if _, err := backend.Open(nil, ObjectRef{ObjectKey: "segment.ts"}); err != nil {
		t.Fatalf("Open() second call error = %v", err)
	}
	if factoryCalls != 2 {
		t.Fatalf("session factory calls = %d, want 2", factoryCalls)
	}
}

func TestSFTPObjectKeyNormalization(t *testing.T) {
	backend, err := NewSFTPBackendFromConfig(config.StorageBackendConfig{
		Name:     "archive-sftp",
		Type:     "sftp",
		Host:     "sftp.example.com",
		Username: "archive-user",
		Password: "secret",
		BasePath: " /archive//segments/ ",
	})
	if err != nil {
		t.Fatalf("NewSFTPBackendFromConfig() error = %v", err)
	}

	cases := []struct {
		name string
		ref  ObjectRef
		want string
	}{
		{
			name: "object key with backslashes",
			ref:  ObjectRef{ObjectKey: `\camera\2026\04\07\segment.ts`},
			want: "archive/segments/camera/2026/04/07/segment.ts",
		},
		{
			name: "relative path fallback",
			ref:  ObjectRef{RelativePath: "camera//2026/04/07/./segment.ts"},
			want: "archive/segments/camera/2026/04/07/segment.ts",
		},
		{
			name: "dot prefix normalization",
			ref:  ObjectRef{ObjectKey: "./camera/one/../two.ts"},
			want: "archive/segments/camera/two.ts",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := backend.normalizeObjectKey(tc.ref)
			if err != nil {
				t.Fatalf("normalizeObjectKey() error = %v", err)
			}
			if got != tc.want {
				t.Fatalf("normalizeObjectKey() = %q, want %q", got, tc.want)
			}
		})
	}

	invalid := []ObjectRef{
		{ObjectKey: ""},
		{ObjectKey: "   "},
		{ObjectKey: "../segment.ts"},
		{ObjectKey: "cam/../../segment.ts"},
		{ObjectKey: "/absolute/segment.ts"},
		{ObjectKey: `..\segment.ts`},
	}
	for _, ref := range invalid {
		if _, err := backend.normalizeObjectKey(ref); err == nil {
			t.Fatalf("normalizeObjectKey(%+v) expected error", ref)
		}
	}
}

func writeTestPrivateKey(t *testing.T) string {
	t.Helper()

	privateKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("rsa.GenerateKey() error = %v", err)
	}
	encoded := pem.EncodeToMemory(&pem.Block{
		Type:  "RSA PRIVATE KEY",
		Bytes: x509.MarshalPKCS1PrivateKey(privateKey),
	})
	keyPath := t.TempDir() + "/id_rsa"
	if err := os.WriteFile(keyPath, encoded, 0o600); err != nil {
		t.Fatalf("os.WriteFile() error = %v", err)
	}
	return keyPath
}

func newTestSSHPublicKey(t *testing.T) ssh.PublicKey {
	t.Helper()

	privateKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("rsa.GenerateKey() error = %v", err)
	}
	publicKey, err := ssh.NewPublicKey(&privateKey.PublicKey)
	if err != nil {
		t.Fatalf("ssh.NewPublicKey() error = %v", err)
	}
	return publicKey
}

func TestSFTPBackendOpen(t *testing.T) {
	t.Run("payload over read limit returns error", func(t *testing.T) {
		prevLimit := maxRemoteOpenReadBytes
		maxRemoteOpenReadBytes = 4
		t.Cleanup(func() {
			maxRemoteOpenReadBytes = prevLimit
		})

		backend := newTestSFTPBackend(t, &fakeSFTPClient{
			files: map[string][]byte{
				"archive/segment.ts": []byte("payload"),
			},
		})

		_, err := backend.Open(nil, ObjectRef{ObjectKey: "segment.ts"})
		if err == nil || !strings.Contains(err.Error(), "exceeds read limit") {
			t.Fatalf("Open() error = %v, want read limit violation", err)
		}
	})

	t.Run("missing object maps to ErrNotFound", func(t *testing.T) {
		backend := newTestSFTPBackend(t, &fakeSFTPClient{
			files: map[string][]byte{},
		})
		_, err := backend.Open(nil, ObjectRef{ObjectKey: "segment.ts"})
		if !errors.Is(err, ErrNotFound) {
			t.Fatalf("Open() error = %v, want ErrNotFound", err)
		}
	})

	t.Run("existing object returns payload", func(t *testing.T) {
		now := time.Date(2026, 4, 7, 12, 34, 0, 0, time.UTC)
		backend := newTestSFTPBackend(t, &fakeSFTPClient{
			files: map[string][]byte{
				"archive/segment.ts": []byte("payload"),
			},
			modTimes: map[string]time.Time{
				"archive/segment.ts": now,
			},
		})

		obj, err := backend.Open(nil, ObjectRef{ObjectKey: "segment.ts"})
		if err != nil {
			t.Fatalf("Open() error = %v", err)
		}
		if obj == nil || obj.Size != 7 || !obj.ModTime.Equal(now) {
			t.Fatalf("Open() object = %+v", obj)
		}
		payload, err := io.ReadAll(obj.Reader)
		if err != nil {
			t.Fatalf("io.ReadAll() error = %v", err)
		}
		if string(payload) != "payload" {
			t.Fatalf("payload = %q, want %q", string(payload), "payload")
		}
	})
}

func TestSFTPBackendPut(t *testing.T) {
	t.Run("successful put returns stat", func(t *testing.T) {
		client := &fakeSFTPClient{
			files:    map[string][]byte{},
			modTimes: map[string]time.Time{},
		}
		backend := newTestSFTPBackend(t, client)

		stat, err := backend.Put(nil, ObjectRef{ObjectKey: "segment.ts"}, bytes.NewReader([]byte("payload")), PutMeta{ContentType: "video/MP2T"})
		if err != nil {
			t.Fatalf("Put() error = %v", err)
		}
		if stat.Size != 7 || stat.ObjectKey != "archive/segment.ts" {
			t.Fatalf("Put() stat = %+v", stat)
		}
		if got := string(client.files["archive/segment.ts"]); got != "payload" {
			t.Fatalf("remote payload = %q, want %q", got, "payload")
		}
	})

	t.Run("copy failure cleans temp object", func(t *testing.T) {
		client := &fakeSFTPClient{
			files:    map[string][]byte{},
			modTimes: map[string]time.Time{},
		}
		backend := newTestSFTPBackend(t, client)

		_, err := backend.Put(nil, ObjectRef{ObjectKey: "segment.ts"}, &errorAfterReader{
			data: []byte("payload"),
			err:  errors.New("source read failed"),
		}, PutMeta{})
		if err == nil {
			t.Fatal("Put() expected error")
		}
		if len(client.removeCalls) == 0 {
			t.Fatalf("removeCalls = %v, expected cleanup remove call", client.removeCalls)
		}
		if strings.Contains(client.removeCalls[0], "segment.ts") && !strings.Contains(client.removeCalls[0], ".part.") {
			t.Fatalf("cleanup removed final object %q, expected temp object", client.removeCalls[0])
		}
	})

	t.Run("rename failure cleans temp and marks retryable", func(t *testing.T) {
		client := &fakeSFTPClient{
			files:    map[string][]byte{},
			modTimes: map[string]time.Time{},
			renameErr: &testNetError{
				msg:     "timeout",
				timeout: true,
			},
		}
		backend := newTestSFTPBackend(t, client)

		_, err := backend.Put(nil, ObjectRef{ObjectKey: "segment.ts"}, bytes.NewReader([]byte("payload")), PutMeta{})
		if err == nil {
			t.Fatal("Put() expected rename error")
		}
		if !IsRetryable(err) {
			t.Fatalf("Put() error should be retryable: %v", err)
		}
		if len(client.removeCalls) == 0 {
			t.Fatalf("removeCalls = %v, expected temp cleanup", client.removeCalls)
		}
	})

	t.Run("close failure cleans temp object", func(t *testing.T) {
		client := &fakeSFTPClient{
			files:    map[string][]byte{},
			modTimes: map[string]time.Time{},
			closeErr: errors.New("flush failed"),
		}
		backend := newTestSFTPBackend(t, client)

		_, err := backend.Put(nil, ObjectRef{ObjectKey: "segment.ts"}, bytes.NewReader([]byte("payload")), PutMeta{})
		if err == nil {
			t.Fatal("Put() expected close error")
		}
		if len(client.removeCalls) == 0 {
			t.Fatalf("removeCalls = %v, expected temp cleanup", client.removeCalls)
		}
	})
}

func TestSFTPBackendStat(t *testing.T) {
	backend := newTestSFTPBackend(t, &fakeSFTPClient{
		files: map[string][]byte{},
	})
	if _, err := backend.Stat(nil, ObjectRef{ObjectKey: "segment.ts"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Stat() error = %v, want ErrNotFound", err)
	}
}

func TestSFTPBackendDelete(t *testing.T) {
	t.Run("existing object deleted", func(t *testing.T) {
		client := &fakeSFTPClient{
			files: map[string][]byte{
				"archive/segment.ts": []byte("payload"),
			},
			modTimes: map[string]time.Time{
				"archive/segment.ts": time.Now().UTC(),
			},
		}
		backend := newTestSFTPBackend(t, client)
		if err := backend.Delete(nil, ObjectRef{ObjectKey: "segment.ts"}); err != nil {
			t.Fatalf("Delete() error = %v", err)
		}
		if _, exists := client.files["archive/segment.ts"]; exists {
			t.Fatal("Delete() did not remove object")
		}
	})

	t.Run("missing object maps to ErrNotFound", func(t *testing.T) {
		backend := newTestSFTPBackend(t, &fakeSFTPClient{
			files: map[string][]byte{},
		})
		if err := backend.Delete(nil, ObjectRef{ObjectKey: "segment.ts"}); !errors.Is(err, ErrNotFound) {
			t.Fatalf("Delete() error = %v, want ErrNotFound", err)
		}
	})

	t.Run("error includes backend operation context", func(t *testing.T) {
		client := &fakeSFTPClient{
			files: map[string][]byte{
				"archive/segment.ts": []byte("payload"),
			},
			modTimes: map[string]time.Time{
				"archive/segment.ts": time.Now().UTC(),
			},
			removeErrByPath: map[string]error{
				"archive/segment.ts": errors.New("permission denied"),
			},
		}
		backend := newTestSFTPBackend(t, client)
		err := backend.Delete(nil, ObjectRef{ObjectKey: "segment.ts"})
		if err == nil {
			t.Fatal("Delete() expected error")
		}
		if !strings.Contains(err.Error(), `sftp backend "archive-sftp" delete "archive/segment.ts" failed`) {
			t.Fatalf("error missing backend/operation context: %v", err)
		}
	})

	t.Run("delete prunes empty parent directories below base path", func(t *testing.T) {
		client := &fakeSFTPClient{
			files: map[string][]byte{
				"archive/camera/2026/04/segment.ts": []byte("payload"),
			},
			modTimes: map[string]time.Time{
				"archive/camera/2026/04/segment.ts": time.Now().UTC(),
			},
		}
		backend := newTestSFTPBackend(t, client)
		if err := backend.Delete(nil, ObjectRef{ObjectKey: "camera/2026/04/segment.ts"}); err != nil {
			t.Fatalf("Delete() error = %v", err)
		}
		want := []string{
			"archive/camera/2026/04",
			"archive/camera/2026",
			"archive/camera",
		}
		if strings.Join(client.removeDirCalls, "|") != strings.Join(want, "|") {
			t.Fatalf("removeDirCalls = %v, want %v", client.removeDirCalls, want)
		}
	})

	t.Run("delete stops pruning when parent stays non-empty", func(t *testing.T) {
		client := &fakeSFTPClient{
			files: map[string][]byte{
				"archive/camera/2026/04/segment.ts": []byte("payload"),
				"archive/camera/2026/keep.ts":       []byte("keep"),
			},
			modTimes: map[string]time.Time{
				"archive/camera/2026/04/segment.ts": time.Now().UTC(),
				"archive/camera/2026/keep.ts":       time.Now().UTC(),
			},
		}
		backend := newTestSFTPBackend(t, client)
		if err := backend.Delete(nil, ObjectRef{ObjectKey: "camera/2026/04/segment.ts"}); err != nil {
			t.Fatalf("Delete() error = %v", err)
		}
		want := []string{
			"archive/camera/2026/04",
			"archive/camera/2026",
		}
		if strings.Join(client.removeDirCalls, "|") != strings.Join(want, "|") {
			t.Fatalf("removeDirCalls = %v, want %v", client.removeDirCalls, want)
		}
	})

	t.Run("delete stays successful when prune hits retryable directory remove failure", func(t *testing.T) {
		client := &fakeSFTPClient{
			files: map[string][]byte{
				"archive/camera/2026/04/segment.ts": []byte("payload"),
			},
			modTimes: map[string]time.Time{
				"archive/camera/2026/04/segment.ts": time.Now().UTC(),
			},
			removeDirErrByPath: map[string]error{
				"archive/camera/2026/04": &testNetError{msg: "write: broken pipe"},
			},
		}
		backend := newTestSFTPBackend(t, client)
		if err := backend.Delete(nil, ObjectRef{ObjectKey: "camera/2026/04/segment.ts"}); err != nil {
			t.Fatalf("Delete() error = %v, want nil after payload delete success", err)
		}
		want := []string{"archive/camera/2026/04"}
		if strings.Join(client.removeDirCalls, "|") != strings.Join(want, "|") {
			t.Fatalf("removeDirCalls = %v, want %v", client.removeDirCalls, want)
		}
	})
}

func TestSFTPBackendRetryableClassification(t *testing.T) {
	cases := []struct {
		name        string
		client      *fakeSFTPClient
		expectRetry bool
	}{
		{
			name: "network timeout is retryable",
			client: &fakeSFTPClient{
				files:    map[string][]byte{},
				modTimes: map[string]time.Time{},
				openFileErr: &testNetError{
					msg:     "dial timeout",
					timeout: true,
				},
			},
			expectRetry: true,
		},
		{
			name: "permission denied is non-retryable",
			client: &fakeSFTPClient{
				files:       map[string][]byte{},
				modTimes:    map[string]time.Time{},
				openFileErr: errors.New("permission denied"),
			},
			expectRetry: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			backend := newTestSFTPBackend(t, tc.client)
			_, err := backend.Put(nil, ObjectRef{ObjectKey: "segment.ts"}, bytes.NewReader([]byte("payload")), PutMeta{})
			if err == nil {
				t.Fatal("Put() expected error")
			}
			if got := IsRetryable(err); got != tc.expectRetry {
				t.Fatalf("IsRetryable(Put err) = %v, want %v (err=%v)", got, tc.expectRetry, err)
			}
		})
	}
}

func TestSFTPBackendPutUsesTempAndAtomicRename(t *testing.T) {
	client := &fakeSFTPClient{
		files:    map[string][]byte{},
		modTimes: map[string]time.Time{},
	}
	backend := newTestSFTPBackend(t, client)

	_, err := backend.Put(nil, ObjectRef{ObjectKey: "camera/segment.ts"}, bytes.NewReader([]byte("payload")), PutMeta{})
	if err != nil {
		t.Fatalf("Put() error = %v", err)
	}
	if len(client.openFileCalls) != 1 {
		t.Fatalf("openFileCalls = %d, want 1", len(client.openFileCalls))
	}
	if len(client.renameCalls) != 1 {
		t.Fatalf("renameCalls = %d, want 1", len(client.renameCalls))
	}

	tempPath := client.openFileCalls[0].Path
	finalPath := "archive/camera/segment.ts"
	if tempPath == finalPath {
		t.Fatalf("tempPath should not equal finalPath: %q", tempPath)
	}
	if !strings.Contains(tempPath, ".part.") {
		t.Fatalf("tempPath = %q, want .part. marker", tempPath)
	}
	if path.Dir(tempPath) != path.Dir(finalPath) {
		t.Fatalf("tempPath dir = %q, final dir = %q", path.Dir(tempPath), path.Dir(finalPath))
	}

	rename := client.renameCalls[0]
	if rename.Old != tempPath || rename.New != finalPath {
		t.Fatalf("rename = %+v, want old=%q new=%q", rename, tempPath, finalPath)
	}
	if got := string(client.files[finalPath]); got != "payload" {
		t.Fatalf("final payload = %q, want %q", got, "payload")
	}
}

func TestSFTPBackendPutAmbiguousFailureStatRecovery(t *testing.T) {
	client := &fakeSFTPClient{
		files:    map[string][]byte{},
		modTimes: map[string]time.Time{},
	}
	client.renameHook = func(oldName string, newName string, c *fakeSFTPClient) error {
		payload, exists := c.files[oldName]
		if !exists {
			return os.ErrNotExist
		}
		c.files[newName] = append([]byte(nil), payload...)
		c.modTimes[newName] = time.Now().UTC()
		delete(c.files, oldName)
		delete(c.modTimes, oldName)
		return io.ErrUnexpectedEOF
	}

	backend := newTestSFTPBackend(t, client)
	stat, err := backend.Put(nil, ObjectRef{ObjectKey: "segment.ts"}, bytes.NewReader([]byte("payload")), PutMeta{})
	if err != nil {
		t.Fatalf("Put() error = %v", err)
	}
	if stat.Size != 7 || stat.ObjectKey != "archive/segment.ts" {
		t.Fatalf("Put() stat = %+v", stat)
	}
}

func newTestSFTPBackend(t *testing.T, client sftpClient) *SFTPBackend {
	t.Helper()
	backend, err := newSFTPBackendFromConfigWithSessionFactory(config.StorageBackendConfig{
		Name:     "archive-sftp",
		Type:     "sftp",
		Host:     "sftp.example.com",
		Username: "archive-user",
		Password: "secret",
		BasePath: "archive",
	}, func() (sftpClient, func(), error) {
		return client, func() {}, nil
	})
	if err != nil {
		t.Fatalf("newSFTPBackendFromConfigWithSessionFactory() error = %v", err)
	}
	return backend
}

type errorAfterReader struct {
	data []byte
	err  error
	done bool
}

func (r *errorAfterReader) Read(p []byte) (int, error) {
	if len(r.data) > 0 {
		n := copy(p, r.data)
		r.data = r.data[n:]
		if len(r.data) == 0 {
			return n, r.err
		}
		return n, nil
	}
	if r.done {
		return 0, io.EOF
	}
	r.done = true
	return 0, r.err
}

type fakeOpenFileCall struct {
	Path  string
	Flags int
}

type fakeRenameCall struct {
	Old string
	New string
}

type fakeSFTPClient struct {
	files map[string][]byte

	modTimes map[string]time.Time

	openFileCalls  []fakeOpenFileCall
	renameCalls    []fakeRenameCall
	removeCalls    []string
	removeDirCalls []string
	mkdirCalls     []string

	openErrByPath      map[string]error
	statErrByPath      map[string]error
	removeErrByPath    map[string]error
	removeDirErrByPath map[string]error
	openFileErr        error
	renameErr          error
	closeErr           error
	mkdirErr           error

	renameHook func(oldName string, newName string, c *fakeSFTPClient) error
}

func (c *fakeSFTPClient) Open(name string) (sftpRemoteFile, error) {
	if err, ok := c.openErrByPath[name]; ok && err != nil {
		return nil, err
	}
	payload, ok := c.files[name]
	if !ok {
		return nil, os.ErrNotExist
	}
	modTime := c.modTimes[name]
	if modTime.IsZero() {
		modTime = time.Now().UTC()
	}
	return &fakeSFTPReadFile{
		reader: bytes.NewReader(payload),
		info: fakeFileInfo{
			name:    path.Base(name),
			size:    int64(len(payload)),
			modTime: modTime,
		},
	}, nil
}

func (c *fakeSFTPClient) OpenFile(name string, flags int) (sftpRemoteFile, error) {
	c.openFileCalls = append(c.openFileCalls, fakeOpenFileCall{Path: name, Flags: flags})
	if c.openFileErr != nil {
		return nil, c.openFileErr
	}
	return &fakeSFTPWriteFile{
		client: c,
		path:   name,
		buf:    &bytes.Buffer{},
	}, nil
}

func (c *fakeSFTPClient) Stat(name string) (os.FileInfo, error) {
	if err, ok := c.statErrByPath[name]; ok && err != nil {
		return nil, err
	}
	payload, ok := c.files[name]
	if !ok {
		return nil, os.ErrNotExist
	}
	modTime := c.modTimes[name]
	if modTime.IsZero() {
		modTime = time.Now().UTC()
	}
	return fakeFileInfo{
		name:    path.Base(name),
		size:    int64(len(payload)),
		modTime: modTime,
	}, nil
}

func (c *fakeSFTPClient) Remove(name string) error {
	c.removeCalls = append(c.removeCalls, name)
	if err, ok := c.removeErrByPath[name]; ok && err != nil {
		return err
	}
	if _, ok := c.files[name]; !ok {
		return os.ErrNotExist
	}
	delete(c.files, name)
	delete(c.modTimes, name)
	return nil
}

func (c *fakeSFTPClient) RemoveDirectory(name string) error {
	c.removeDirCalls = append(c.removeDirCalls, name)
	if err, ok := c.removeDirErrByPath[name]; ok && err != nil {
		return err
	}
	prefix := strings.Trim(name, "/") + "/"
	for filePath := range c.files {
		if strings.HasPrefix(strings.Trim(filePath, "/"), prefix) {
			return errors.New("directory not empty")
		}
	}
	return nil
}

func (c *fakeSFTPClient) Rename(oldName string, newName string) error {
	c.renameCalls = append(c.renameCalls, fakeRenameCall{Old: oldName, New: newName})
	if c.renameHook != nil {
		return c.renameHook(oldName, newName, c)
	}
	if c.renameErr != nil {
		return c.renameErr
	}
	payload, ok := c.files[oldName]
	if !ok {
		return os.ErrNotExist
	}
	c.files[newName] = append([]byte(nil), payload...)
	c.modTimes[newName] = time.Now().UTC()
	delete(c.files, oldName)
	delete(c.modTimes, oldName)
	return nil
}

func (c *fakeSFTPClient) MkdirAll(dirPath string) error {
	c.mkdirCalls = append(c.mkdirCalls, dirPath)
	if c.mkdirErr != nil {
		return c.mkdirErr
	}
	return nil
}

func (c *fakeSFTPClient) Close() error {
	return nil
}

type fakeSFTPReadFile struct {
	reader *bytes.Reader
	info   fakeFileInfo
}

func (f *fakeSFTPReadFile) Read(p []byte) (int, error) {
	return f.reader.Read(p)
}

func (f *fakeSFTPReadFile) Write(p []byte) (int, error) {
	return 0, errors.New("write not supported")
}

func (f *fakeSFTPReadFile) Close() error {
	return nil
}

func (f *fakeSFTPReadFile) Stat() (os.FileInfo, error) {
	return f.info, nil
}

type fakeSFTPWriteFile struct {
	client *fakeSFTPClient
	path   string
	buf    *bytes.Buffer
}

func (f *fakeSFTPWriteFile) Read(p []byte) (int, error) {
	return 0, io.EOF
}

func (f *fakeSFTPWriteFile) Write(p []byte) (int, error) {
	return f.buf.Write(p)
}

func (f *fakeSFTPWriteFile) Close() error {
	if f.client.closeErr != nil {
		return f.client.closeErr
	}
	if f.client.files == nil {
		f.client.files = make(map[string][]byte)
	}
	if f.client.modTimes == nil {
		f.client.modTimes = make(map[string]time.Time)
	}
	f.client.files[f.path] = append([]byte(nil), f.buf.Bytes()...)
	f.client.modTimes[f.path] = time.Now().UTC()
	return nil
}

func (f *fakeSFTPWriteFile) Stat() (os.FileInfo, error) {
	return fakeFileInfo{
		name:    path.Base(f.path),
		size:    int64(f.buf.Len()),
		modTime: time.Now().UTC(),
	}, nil
}

type fakeFileInfo struct {
	name    string
	size    int64
	modTime time.Time
}

func (fi fakeFileInfo) Name() string {
	return fi.name
}

func (fi fakeFileInfo) Size() int64 {
	return fi.size
}

func (fi fakeFileInfo) Mode() os.FileMode {
	return 0o644
}

func (fi fakeFileInfo) ModTime() time.Time {
	return fi.modTime
}

func (fi fakeFileInfo) IsDir() bool {
	return false
}

func (fi fakeFileInfo) Sys() interface{} {
	return nil
}
