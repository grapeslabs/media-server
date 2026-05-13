package archivestorage

import (
	"bytes"
	"crypto/tls"
	"errors"
	"io"
	"net/textproto"
	"os"
	"path"
	"strings"
	"testing"
	"time"

	"videostream/internal/config"
)

func TestFTPBackendConstructor(t *testing.T) {
	base := config.StorageBackendConfig{
		Name:     "archive-ftp",
		Type:     "ftp",
		Host:     "ftp.example.com",
		Username: "archive-user",
		Password: "secret",
		BasePath: " /archive//segments/ ",
	}

	cases := []struct {
		name        string
		override    func(*config.StorageBackendConfig)
		wantErrPart string
	}{
		{
			name: "non ftp type",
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
			name: "missing password",
			override: func(cfg *config.StorageBackendConfig) {
				cfg.Password = ""
			},
			wantErrPart: "password",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := base
			tc.override(&cfg)
			if _, err := NewFTPBackendFromConfig(cfg); err == nil {
				t.Fatalf("NewFTPBackendFromConfig() expected error")
			} else if !strings.Contains(strings.ToLower(err.Error()), strings.ToLower(tc.wantErrPart)) {
				t.Fatalf("error = %q, expected substring %q", err.Error(), tc.wantErrPart)
			}
		})
	}
}

func TestFTPBackendTLSModes(t *testing.T) {
	plainBackend, err := NewFTPBackendFromConfig(config.StorageBackendConfig{
		Name:     "archive-ftp",
		Type:     "ftp",
		Host:     "ftp.example.com",
		Username: "archive-user",
		Password: "secret",
		BasePath: " /archive//segments/ ",
		UseTLS:   false,
	})
	if err != nil {
		t.Fatalf("NewFTPBackendFromConfig() error = %v", err)
	}
	if plainBackend.port != defaultFTPPort {
		t.Fatalf("plainBackend.port = %d, want %d", plainBackend.port, defaultFTPPort)
	}
	if plainBackend.basePath != "archive/segments" {
		t.Fatalf("plainBackend.basePath = %q, want %q", plainBackend.basePath, "archive/segments")
	}
	if plainBackend.dialMode != ftpDialModePlain {
		t.Fatalf("plainBackend.dialMode = %q, want %q", plainBackend.dialMode, ftpDialModePlain)
	}
	if plainBackend.tlsConfig != nil {
		t.Fatalf("plainBackend.tlsConfig = %#v, want nil", plainBackend.tlsConfig)
	}
	if plainBackend.sessionPool != nil {
		t.Fatalf("session pool must be nil when max_concurrent_uploads is unset")
	}

	tlsBackend, err := NewFTPBackendFromConfig(config.StorageBackendConfig{
		Name:                 "archive-ftp-tls",
		Type:                 "ftp",
		Host:                 "ftp-tls.example.com",
		Username:             "archive-user",
		Password:             "secret",
		Port:                 2121,
		BasePath:             "archive",
		UseTLS:               true,
		MaxConcurrentUploads: 4,
	})
	if err != nil {
		t.Fatalf("NewFTPBackendFromConfig() tls error = %v", err)
	}
	if tlsBackend.port != 2121 {
		t.Fatalf("tlsBackend.port = %d, want 2121", tlsBackend.port)
	}
	if tlsBackend.dialMode != ftpDialModeExplicitTLS {
		t.Fatalf("tlsBackend.dialMode = %q, want %q", tlsBackend.dialMode, ftpDialModeExplicitTLS)
	}
	if tlsBackend.tlsConfig == nil {
		t.Fatal("tlsBackend.tlsConfig = nil, want configured tls.Config")
	}
	if tlsBackend.tlsConfig.ServerName != "ftp-tls.example.com" {
		t.Fatalf("tlsBackend.tlsConfig.ServerName = %q, want %q", tlsBackend.tlsConfig.ServerName, "ftp-tls.example.com")
	}
	if tlsBackend.tlsConfig.MinVersion != tls.VersionTLS12 {
		t.Fatalf("tlsBackend.tlsConfig.MinVersion = %d, want %d", tlsBackend.tlsConfig.MinVersion, tls.VersionTLS12)
	}
	if cap(tlsBackend.sessionPool) != 4 {
		t.Fatalf("session pool cap = %d, want %d", cap(tlsBackend.sessionPool), 4)
	}
}

func TestFTPBackendSessionPoolReusesHealthySession(t *testing.T) {
	factoryCalls := 0
	client := &fakeFTPClient{
		files: map[string][]byte{
			"archive/segment.ts": []byte("payload"),
		},
	}
	backend, err := newFTPBackendFromConfigWithSessionFactory(config.StorageBackendConfig{
		Name:                 "archive-ftp",
		Type:                 "ftp",
		Host:                 "ftp.example.com",
		Username:             "archive-user",
		Password:             "secret",
		BasePath:             "archive",
		MaxConcurrentUploads: 1,
	}, func() (ftpClient, func(), error) {
		factoryCalls++
		return client, func() {}, nil
	})
	if err != nil {
		t.Fatalf("newFTPBackendFromConfigWithSessionFactory() error = %v", err)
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

func TestFTPBackendSessionPoolDropsRetryableFailures(t *testing.T) {
	factoryCalls := 0
	backend, err := newFTPBackendFromConfigWithSessionFactory(config.StorageBackendConfig{
		Name:                 "archive-ftp",
		Type:                 "ftp",
		Host:                 "ftp.example.com",
		Username:             "archive-user",
		Password:             "secret",
		BasePath:             "archive",
		MaxConcurrentUploads: 1,
	}, func() (ftpClient, func(), error) {
		factoryCalls++
		if factoryCalls == 1 {
			return &fakeFTPClient{
				retrErrByPath: map[string]error{
					"archive/segment.ts": &testNetError{msg: "timeout", timeout: true},
				},
			}, func() {}, nil
		}
		return &fakeFTPClient{
			files: map[string][]byte{
				"archive/segment.ts": []byte("payload"),
			},
		}, func() {}, nil
	})
	if err != nil {
		t.Fatalf("newFTPBackendFromConfigWithSessionFactory() error = %v", err)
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

func TestFTPBackendSessionPoolDropsStaleSessionOnNoOp(t *testing.T) {
	factoryCalls := 0
	healthy := &fakeFTPClient{
		files: map[string][]byte{
			"archive/segment.ts": []byte("payload"),
		},
	}
	backend, err := newFTPBackendFromConfigWithSessionFactory(config.StorageBackendConfig{
		Name:                 "archive-ftp",
		Type:                 "ftp",
		Host:                 "ftp.example.com",
		Username:             "archive-user",
		Password:             "secret",
		BasePath:             "archive",
		MaxConcurrentUploads: 1,
	}, func() (ftpClient, func(), error) {
		factoryCalls++
		return healthy, func() {}, nil
	})
	if err != nil {
		t.Fatalf("newFTPBackendFromConfigWithSessionFactory() error = %v", err)
	}

	staleClosed := 0
	stale := &fakeFTPClient{
		noopErr: &testNetError{msg: "broken pipe"},
	}
	backend.sessionPool <- ftpPooledSession{
		client: stale,
		closeFn: func() {
			staleClosed++
		},
	}

	if _, err := backend.Open(nil, ObjectRef{ObjectKey: "segment.ts"}); err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	if stale.noopCalls != 1 {
		t.Fatalf("stale pooled session noopCalls = %d, want 1", stale.noopCalls)
	}
	if staleClosed != 1 {
		t.Fatalf("stale pooled session close count = %d, want 1", staleClosed)
	}
	if factoryCalls != 1 {
		t.Fatalf("session factory calls = %d, want 1 fresh session", factoryCalls)
	}
}

func TestFTPObjectKeyNormalization(t *testing.T) {
	backend, err := NewFTPBackendFromConfig(config.StorageBackendConfig{
		Name:     "archive-ftp",
		Type:     "ftp",
		Host:     "ftp.example.com",
		Username: "archive-user",
		Password: "secret",
		BasePath: " /archive//segments/ ",
	})
	if err != nil {
		t.Fatalf("NewFTPBackendFromConfig() error = %v", err)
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

func TestFTPBackendOpen(t *testing.T) {
	t.Run("payload over read limit returns error", func(t *testing.T) {
		prevLimit := maxRemoteOpenReadBytes
		maxRemoteOpenReadBytes = 4
		t.Cleanup(func() {
			maxRemoteOpenReadBytes = prevLimit
		})

		backend := newTestFTPBackend(t, &fakeFTPClient{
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
		backend := newTestFTPBackend(t, &fakeFTPClient{
			files: map[string][]byte{},
		})
		_, err := backend.Open(nil, ObjectRef{ObjectKey: "segment.ts"})
		if !errors.Is(err, ErrNotFound) {
			t.Fatalf("Open() error = %v, want ErrNotFound", err)
		}
	})

	t.Run("existing object returns payload", func(t *testing.T) {
		now := time.Date(2026, 4, 8, 12, 0, 0, 0, time.UTC)
		backend := newTestFTPBackend(t, &fakeFTPClient{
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
		payload, err := io.ReadAll(obj.Reader)
		if err != nil {
			t.Fatalf("io.ReadAll() error = %v", err)
		}
		if string(payload) != "payload" {
			t.Fatalf("payload = %q, want %q", string(payload), "payload")
		}
		if obj.Size != 7 || !obj.ModTime.Equal(now) {
			t.Fatalf("Open() object = %+v", obj)
		}
	})
}

func TestFTPBackendPut(t *testing.T) {
	t.Run("successful put returns stat", func(t *testing.T) {
		client := &fakeFTPClient{
			files:    map[string][]byte{},
			modTimes: map[string]time.Time{},
		}
		backend := newTestFTPBackend(t, client)
		stat, err := backend.Put(nil, ObjectRef{ObjectKey: "segment.ts"}, bytes.NewReader([]byte("payload")), PutMeta{ContentType: "video/MP2T"})
		if err != nil {
			t.Fatalf("Put() error = %v", err)
		}
		if stat.ObjectKey != "archive/segment.ts" || stat.Size != 7 || stat.ContentType != "video/MP2T" {
			t.Fatalf("Put() stat = %+v", stat)
		}
		if got := string(client.files["archive/segment.ts"]); got != "payload" {
			t.Fatalf("remote payload = %q, want %q", got, "payload")
		}
	})

	t.Run("source read failure cleans temp object", func(t *testing.T) {
		client := &fakeFTPClient{
			files:    map[string][]byte{},
			modTimes: map[string]time.Time{},
		}
		backend := newTestFTPBackend(t, client)
		_, err := backend.Put(nil, ObjectRef{ObjectKey: "segment.ts"}, &errorAfterReader{
			data: []byte("payload"),
			err:  errors.New("source read failed"),
		}, PutMeta{})
		if err == nil {
			t.Fatal("Put() expected error")
		}
		if len(client.deleteCalls) == 0 {
			t.Fatalf("deleteCalls = %v, want temp cleanup call", client.deleteCalls)
		}
		if strings.Contains(client.deleteCalls[0], "segment.ts") && !strings.Contains(client.deleteCalls[0], ".part.") {
			t.Fatalf("cleanup deleted final object %q, want temp object", client.deleteCalls[0])
		}
	})

	t.Run("rename failure cleans temp and marks retryable", func(t *testing.T) {
		client := &fakeFTPClient{
			files:    map[string][]byte{},
			modTimes: map[string]time.Time{},
			renameErr: &testNetError{
				msg:     "timeout",
				timeout: true,
			},
		}
		backend := newTestFTPBackend(t, client)
		_, err := backend.Put(nil, ObjectRef{ObjectKey: "segment.ts"}, bytes.NewReader([]byte("payload")), PutMeta{})
		if err == nil {
			t.Fatal("Put() expected rename error")
		}
		if !IsRetryable(err) {
			t.Fatalf("Put() error should be retryable: %v", err)
		}
		if len(client.deleteCalls) == 0 {
			t.Fatalf("deleteCalls = %v, want temp cleanup", client.deleteCalls)
		}
	})
}

func TestFTPBackendStat(t *testing.T) {
	backend := newTestFTPBackend(t, &fakeFTPClient{
		files: map[string][]byte{},
	})
	if _, err := backend.Stat(nil, ObjectRef{ObjectKey: "segment.ts"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Stat() error = %v, want ErrNotFound", err)
	}
}

func TestFTPNotFoundClassification(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{
			name: "file size missing after delete",
			err:  &textproto.Error{Code: 550, Msg: "Could not get file size."},
			want: true,
		},
		{
			name: "plain text file size missing",
			err:  errors.New("550 Could not get file size."),
			want: true,
		},
		{
			name: "open missing file",
			err:  &textproto.Error{Code: 550, Msg: "Failed to open file."},
			want: true,
		},
		{
			name: "permission denied is not missing",
			err:  &textproto.Error{Code: 550, Msg: "permission denied"},
			want: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := isFTPNotFound(tc.err); got != tc.want {
				t.Fatalf("isFTPNotFound(%v) = %v, want %v", tc.err, got, tc.want)
			}
		})
	}
}

func TestFTPBackendDelete(t *testing.T) {
	t.Run("existing object deleted", func(t *testing.T) {
		client := &fakeFTPClient{
			files: map[string][]byte{
				"archive/segment.ts": []byte("payload"),
			},
			modTimes: map[string]time.Time{
				"archive/segment.ts": time.Now().UTC(),
			},
		}
		backend := newTestFTPBackend(t, client)
		if err := backend.Delete(nil, ObjectRef{ObjectKey: "segment.ts"}); err != nil {
			t.Fatalf("Delete() error = %v", err)
		}
		if _, exists := client.files["archive/segment.ts"]; exists {
			t.Fatal("Delete() did not remove object")
		}
	})

	t.Run("missing object maps to ErrNotFound", func(t *testing.T) {
		backend := newTestFTPBackend(t, &fakeFTPClient{
			files: map[string][]byte{},
		})
		if err := backend.Delete(nil, ObjectRef{ObjectKey: "segment.ts"}); !errors.Is(err, ErrNotFound) {
			t.Fatalf("Delete() error = %v, want ErrNotFound", err)
		}
	})

	t.Run("error includes backend operation context", func(t *testing.T) {
		client := &fakeFTPClient{
			files: map[string][]byte{
				"archive/segment.ts": []byte("payload"),
			},
			modTimes: map[string]time.Time{
				"archive/segment.ts": time.Now().UTC(),
			},
			deleteErrByPath: map[string]error{
				"archive/segment.ts": errors.New("permission denied"),
			},
		}
		backend := newTestFTPBackend(t, client)
		err := backend.Delete(nil, ObjectRef{ObjectKey: "segment.ts"})
		if err == nil {
			t.Fatal("Delete() expected error")
		}
		if !strings.Contains(err.Error(), `ftp backend "archive-ftp" delete "archive/segment.ts" failed`) {
			t.Fatalf("error missing backend/operation context: %v", err)
		}
	})

	t.Run("retryable stat failure retries on fresh session", func(t *testing.T) {
		factoryCalls := 0
		firstClient := &fakeFTPClient{
			fileSizeErrByPath: map[string]error{
				"archive/segment.ts": &testNetError{msg: "write: broken pipe"},
			},
		}
		secondClient := &fakeFTPClient{
			files: map[string][]byte{
				"archive/segment.ts": []byte("payload"),
			},
			modTimes: map[string]time.Time{
				"archive/segment.ts": time.Now().UTC(),
			},
		}

		backend, err := newFTPBackendFromConfigWithSessionFactory(config.StorageBackendConfig{
			Name:     "archive-ftp",
			Type:     "ftp",
			Host:     "ftp.example.com",
			Username: "archive-user",
			Password: "secret",
			BasePath: "archive",
		}, func() (ftpClient, func(), error) {
			factoryCalls++
			if factoryCalls == 1 {
				return firstClient, func() {}, nil
			}
			return secondClient, func() {}, nil
		})
		if err != nil {
			t.Fatalf("newFTPBackendFromConfigWithSessionFactory() error = %v", err)
		}

		if err := backend.Delete(nil, ObjectRef{ObjectKey: "segment.ts"}); err != nil {
			t.Fatalf("Delete() error = %v", err)
		}
		if factoryCalls != 2 {
			t.Fatalf("session factory calls = %d, want 2", factoryCalls)
		}
		if len(secondClient.deleteCalls) != 1 || secondClient.deleteCalls[0] != "archive/segment.ts" {
			t.Fatalf("second session deleteCalls = %+v, want archive/segment.ts", secondClient.deleteCalls)
		}
		if _, ok := secondClient.files["archive/segment.ts"]; ok {
			t.Fatal("Delete() must remove object on retry-success session")
		}
	})

	t.Run("delete prunes empty parent directories below base path", func(t *testing.T) {
		client := &fakeFTPClient{
			files: map[string][]byte{
				"archive/camera/2026/04/segment.ts": []byte("payload"),
			},
			modTimes: map[string]time.Time{
				"archive/camera/2026/04/segment.ts": time.Now().UTC(),
			},
		}
		backend := newTestFTPBackend(t, client)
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
		client := &fakeFTPClient{
			files: map[string][]byte{
				"archive/camera/2026/04/segment.ts": []byte("payload"),
				"archive/camera/2026/keep.ts":       []byte("keep"),
			},
			modTimes: map[string]time.Time{
				"archive/camera/2026/04/segment.ts": time.Now().UTC(),
				"archive/camera/2026/keep.ts":       time.Now().UTC(),
			},
		}
		backend := newTestFTPBackend(t, client)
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
		client := &fakeFTPClient{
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
		backend := newTestFTPBackend(t, client)
		if err := backend.Delete(nil, ObjectRef{ObjectKey: "camera/2026/04/segment.ts"}); err != nil {
			t.Fatalf("Delete() error = %v, want nil after payload delete success", err)
		}
		want := []string{"archive/camera/2026/04"}
		if strings.Join(client.removeDirCalls, "|") != strings.Join(want, "|") {
			t.Fatalf("removeDirCalls = %v, want %v", client.removeDirCalls, want)
		}
	})
}

func TestFTPBackendRetryableClassification(t *testing.T) {
	cases := []struct {
		name        string
		client      *fakeFTPClient
		expectRetry bool
	}{
		{
			name: "network timeout is retryable",
			client: &fakeFTPClient{
				files:    map[string][]byte{},
				modTimes: map[string]time.Time{},
				storErr: &testNetError{
					msg:     "dial timeout",
					timeout: true,
				},
			},
			expectRetry: true,
		},
		{
			name: "broken pipe text is retryable even when net error flags are false",
			client: &fakeFTPClient{
				files:    map[string][]byte{},
				modTimes: map[string]time.Time{},
				storErr: &testNetError{
					msg: "write: broken pipe",
				},
			},
			expectRetry: true,
		},
		{
			name: "permission denied is non-retryable",
			client: &fakeFTPClient{
				files:    map[string][]byte{},
				modTimes: map[string]time.Time{},
				storErr: &textproto.Error{
					Code: 550,
					Msg:  "permission denied",
				},
			},
			expectRetry: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			backend := newTestFTPBackend(t, tc.client)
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

func TestFTPBackendPutUsesTempAndAtomicRename(t *testing.T) {
	client := &fakeFTPClient{
		files:    map[string][]byte{},
		modTimes: map[string]time.Time{},
	}
	backend := newTestFTPBackend(t, client)
	_, err := backend.Put(nil, ObjectRef{ObjectKey: "camera/segment.ts"}, bytes.NewReader([]byte("payload")), PutMeta{})
	if err != nil {
		t.Fatalf("Put() error = %v", err)
	}
	if len(client.storCalls) != 1 {
		t.Fatalf("storCalls = %d, want 1", len(client.storCalls))
	}
	if len(client.renameCalls) != 1 {
		t.Fatalf("renameCalls = %d, want 1", len(client.renameCalls))
	}

	tempPath := client.storCalls[0]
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
	if rename.old != tempPath || rename.new != finalPath {
		t.Fatalf("rename = %+v, want old=%q new=%q", rename, tempPath, finalPath)
	}
	if got := string(client.files[finalPath]); got != "payload" {
		t.Fatalf("final payload = %q, want %q", got, "payload")
	}
}

func TestFTPBackendPutAmbiguousFailureStatRecovery(t *testing.T) {
	client := &fakeFTPClient{
		files:    map[string][]byte{},
		modTimes: map[string]time.Time{},
	}
	client.renameHook = func(oldName string, newName string, c *fakeFTPClient) error {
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

	backend := newTestFTPBackend(t, client)
	stat, err := backend.Put(nil, ObjectRef{ObjectKey: "segment.ts"}, bytes.NewReader([]byte("payload")), PutMeta{})
	if err != nil {
		t.Fatalf("Put() error = %v", err)
	}
	if stat.Size != 7 || stat.ObjectKey != "archive/segment.ts" {
		t.Fatalf("Put() stat = %+v", stat)
	}
}

func TestFTPBackendPutCreateDirectoryOperationFailedAsExisting(t *testing.T) {
	client := &fakeFTPClient{
		files:    map[string][]byte{},
		modTimes: map[string]time.Time{},
		makeDirErrByPath: map[string]error{
			"archive/camera": &textproto.Error{
				Code: 550,
				Msg:  "Create directory operation failed.",
			},
		},
	}
	backend := newTestFTPBackend(t, client)

	stat, err := backend.Put(nil, ObjectRef{ObjectKey: "camera/segment.ts"}, bytes.NewReader([]byte("payload")), PutMeta{})
	if err != nil {
		t.Fatalf("Put() error = %v", err)
	}
	if stat.ObjectKey != "archive/camera/segment.ts" {
		t.Fatalf("Put() object key = %q, want %q", stat.ObjectKey, "archive/camera/segment.ts")
	}
	if got := string(client.files["archive/camera/segment.ts"]); got != "payload" {
		t.Fatalf("remote payload = %q, want %q", got, "payload")
	}
}

func newTestFTPBackend(t *testing.T, client ftpClient) *FTPBackend {
	t.Helper()
	backend, err := newFTPBackendFromConfigWithSessionFactory(config.StorageBackendConfig{
		Name:     "archive-ftp",
		Type:     "ftp",
		Host:     "ftp.example.com",
		Username: "archive-user",
		Password: "secret",
		BasePath: "archive",
	}, func() (ftpClient, func(), error) {
		return client, func() {}, nil
	})
	if err != nil {
		t.Fatalf("newFTPBackendFromConfigWithSessionFactory() error = %v", err)
	}
	return backend
}

type fakeFTPRenameCall struct {
	old string
	new string
}

type fakeFTPClient struct {
	files map[string][]byte

	modTimes map[string]time.Time

	storCalls      []string
	renameCalls    []fakeFTPRenameCall
	deleteCalls    []string
	makeDirCalls   []string
	removeDirCalls []string

	retrErrByPath      map[string]error
	fileSizeErrByPath  map[string]error
	getTimeErrByPath   map[string]error
	deleteErrByPath    map[string]error
	makeDirErrByPath   map[string]error
	removeDirErrByPath map[string]error
	storErr            error
	renameErr          error
	noopErr            error

	noopCalls int

	renameHook func(oldName string, newName string, c *fakeFTPClient) error
}

func (c *fakeFTPClient) Login(user string, password string) error {
	return nil
}

func (c *fakeFTPClient) Retr(name string) (io.ReadCloser, error) {
	if err, ok := c.retrErrByPath[name]; ok && err != nil {
		return nil, err
	}
	payload, ok := c.files[name]
	if !ok {
		return nil, os.ErrNotExist
	}
	return io.NopCloser(bytes.NewReader(payload)), nil
}

func (c *fakeFTPClient) Stor(name string, r io.Reader) error {
	c.storCalls = append(c.storCalls, name)
	if c.storErr != nil {
		return c.storErr
	}
	payload, err := io.ReadAll(r)
	if err != nil {
		return err
	}
	if c.files == nil {
		c.files = make(map[string][]byte)
	}
	if c.modTimes == nil {
		c.modTimes = make(map[string]time.Time)
	}
	c.files[name] = append([]byte(nil), payload...)
	c.modTimes[name] = time.Now().UTC()
	return nil
}

func (c *fakeFTPClient) Rename(from string, to string) error {
	c.renameCalls = append(c.renameCalls, fakeFTPRenameCall{old: from, new: to})
	if c.renameHook != nil {
		return c.renameHook(from, to, c)
	}
	if c.renameErr != nil {
		return c.renameErr
	}
	payload, ok := c.files[from]
	if !ok {
		return os.ErrNotExist
	}
	c.files[to] = append([]byte(nil), payload...)
	c.modTimes[to] = time.Now().UTC()
	delete(c.files, from)
	delete(c.modTimes, from)
	return nil
}

func (c *fakeFTPClient) Delete(name string) error {
	c.deleteCalls = append(c.deleteCalls, name)
	if err, ok := c.deleteErrByPath[name]; ok && err != nil {
		return err
	}
	if _, ok := c.files[name]; !ok {
		return os.ErrNotExist
	}
	delete(c.files, name)
	delete(c.modTimes, name)
	return nil
}

func (c *fakeFTPClient) MakeDir(dirPath string) error {
	c.makeDirCalls = append(c.makeDirCalls, dirPath)
	if err, ok := c.makeDirErrByPath[dirPath]; ok && err != nil {
		return err
	}
	return nil
}

func (c *fakeFTPClient) RemoveDir(dirPath string) error {
	c.removeDirCalls = append(c.removeDirCalls, dirPath)
	if err, ok := c.removeDirErrByPath[dirPath]; ok && err != nil {
		return err
	}
	prefix := strings.Trim(dirPath, "/") + "/"
	for name := range c.files {
		if strings.HasPrefix(strings.Trim(name, "/"), prefix) {
			return &textproto.Error{Code: 550, Msg: "directory not empty"}
		}
	}
	return nil
}

func (c *fakeFTPClient) FileSize(name string) (int64, error) {
	if err, ok := c.fileSizeErrByPath[name]; ok && err != nil {
		return 0, err
	}
	payload, ok := c.files[name]
	if !ok {
		return 0, os.ErrNotExist
	}
	return int64(len(payload)), nil
}

func (c *fakeFTPClient) GetTime(name string) (time.Time, error) {
	if err, ok := c.getTimeErrByPath[name]; ok && err != nil {
		return time.Time{}, err
	}
	modTime, ok := c.modTimes[name]
	if !ok {
		return time.Time{}, os.ErrNotExist
	}
	return modTime, nil
}

func (c *fakeFTPClient) NoOp() error {
	c.noopCalls++
	return c.noopErr
}

func (c *fakeFTPClient) Quit() error {
	return nil
}
