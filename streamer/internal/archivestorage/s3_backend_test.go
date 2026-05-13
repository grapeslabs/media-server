package archivestorage

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"videostream/internal/config"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/smithy-go"
)

func TestIsRetryable(t *testing.T) {
	baseErr := errors.New("boom")

	cases := []struct {
		name string
		err  error
		want bool
	}{
		{name: "nil", err: nil, want: false},
		{name: "plain error", err: baseErr, want: false},
		{name: "explicit non retryable", err: WrapRetryable(baseErr, false), want: false},
		{name: "retryable", err: Retryable(baseErr), want: true},
		{name: "retryable wrapped", err: fmt.Errorf("outer: %w", Retryable(baseErr)), want: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := IsRetryable(tc.err); got != tc.want {
				t.Fatalf("IsRetryable() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestS3BackendConstructor(t *testing.T) {
	base := config.StorageBackendConfig{
		Name:            "archive-s3",
		Type:            "s3",
		Endpoint:        "s3.example.com",
		Bucket:          "archive",
		AccessKeyID:     "key",
		SecretAccessKey: "secret",
		Region:          "eu-central-1",
		Prefix:          "segments",
		UseSSL:          true,
	}

	if _, err := NewS3BackendFromConfig(base); err != nil {
		t.Fatalf("NewS3BackendFromConfig(valid) error = %v", err)
	}

	cases := []struct {
		name        string
		override    func(*config.StorageBackendConfig)
		wantErrPart string
	}{
		{
			name: "non s3 type",
			override: func(cfg *config.StorageBackendConfig) {
				cfg.Type = "sftp"
			},
			wantErrPart: "type",
		},
		{
			name: "missing endpoint",
			override: func(cfg *config.StorageBackendConfig) {
				cfg.Endpoint = " "
			},
			wantErrPart: "endpoint",
		},
		{
			name: "missing bucket",
			override: func(cfg *config.StorageBackendConfig) {
				cfg.Bucket = ""
			},
			wantErrPart: "bucket",
		},
		{
			name: "missing access key",
			override: func(cfg *config.StorageBackendConfig) {
				cfg.AccessKeyID = ""
			},
			wantErrPart: "access_key_id",
		},
		{
			name: "missing secret key",
			override: func(cfg *config.StorageBackendConfig) {
				cfg.SecretAccessKey = ""
			},
			wantErrPart: "secret_access_key",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := base
			tc.override(&cfg)
			if _, err := NewS3BackendFromConfig(cfg); err == nil {
				t.Fatalf("NewS3BackendFromConfig() expected error")
			} else if !strings.Contains(strings.ToLower(err.Error()), strings.ToLower(tc.wantErrPart)) {
				t.Fatalf("error = %q, expected substring %q", err.Error(), tc.wantErrPart)
			}
		})
	}
}

func TestS3ObjectKeyNormalization(t *testing.T) {
	backend, err := NewS3BackendFromConfig(config.StorageBackendConfig{
		Name:            "archive-s3",
		Type:            "s3",
		Endpoint:        "s3.example.com",
		Bucket:          "archive",
		AccessKeyID:     "key",
		SecretAccessKey: "secret",
		Prefix:          " /archive//segments/ ",
		UseSSL:          true,
	})
	if err != nil {
		t.Fatalf("NewS3BackendFromConfig(valid) error = %v", err)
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

type fakeS3Client struct {
	getFn    func(context.Context, *s3.GetObjectInput) (*s3.GetObjectOutput, error)
	putFn    func(context.Context, *s3.PutObjectInput) (*s3.PutObjectOutput, error)
	headFn   func(context.Context, *s3.HeadObjectInput) (*s3.HeadObjectOutput, error)
	deleteFn func(context.Context, *s3.DeleteObjectInput) (*s3.DeleteObjectOutput, error)
}

func (f *fakeS3Client) GetObject(ctx context.Context, params *s3.GetObjectInput, _ ...func(*s3.Options)) (*s3.GetObjectOutput, error) {
	if f.getFn == nil {
		return nil, errors.New("unexpected GetObject")
	}
	return f.getFn(ctx, params)
}

func (f *fakeS3Client) PutObject(ctx context.Context, params *s3.PutObjectInput, _ ...func(*s3.Options)) (*s3.PutObjectOutput, error) {
	if f.putFn == nil {
		return nil, errors.New("unexpected PutObject")
	}
	return f.putFn(ctx, params)
}

func (f *fakeS3Client) HeadObject(ctx context.Context, params *s3.HeadObjectInput, _ ...func(*s3.Options)) (*s3.HeadObjectOutput, error) {
	if f.headFn == nil {
		return nil, errors.New("unexpected HeadObject")
	}
	return f.headFn(ctx, params)
}

func (f *fakeS3Client) DeleteObject(ctx context.Context, params *s3.DeleteObjectInput, _ ...func(*s3.Options)) (*s3.DeleteObjectOutput, error) {
	if f.deleteFn == nil {
		return nil, errors.New("unexpected DeleteObject")
	}
	return f.deleteFn(ctx, params)
}

type testAPIError struct {
	code   string
	msg    string
	status int
}

func (e *testAPIError) Error() string {
	return e.msg
}

func (e *testAPIError) ErrorCode() string {
	return e.code
}

func (e *testAPIError) ErrorMessage() string {
	return e.msg
}

func (e *testAPIError) ErrorFault() smithy.ErrorFault {
	if e.status >= 500 {
		return smithy.FaultServer
	}
	return smithy.FaultClient
}

func (e *testAPIError) HTTPStatusCode() int {
	return e.status
}

type testNetError struct {
	msg     string
	timeout bool
	temp    bool
}

func (e *testNetError) Error() string {
	return e.msg
}

func (e *testNetError) Timeout() bool {
	return e.timeout
}

func (e *testNetError) Temporary() bool {
	return e.temp
}

var _ net.Error = (*testNetError)(nil)

func newTestS3Backend(t *testing.T, client s3API) *S3Backend {
	t.Helper()
	backend, err := newS3BackendFromConfigWithClientFactory(
		config.StorageBackendConfig{
			Name:            "archive-s3",
			Type:            "s3",
			Endpoint:        "s3.example.com",
			Bucket:          "archive",
			AccessKeyID:     "key",
			SecretAccessKey: "secret",
			Region:          "eu-central-1",
			Prefix:          "archive",
			UseSSL:          true,
		},
		func(config.StorageBackendConfig) (s3API, error) {
			return client, nil
		},
	)
	if err != nil {
		t.Fatalf("newS3BackendFromConfigWithClientFactory() error = %v", err)
	}
	return backend
}

func TestS3BackendOpen(t *testing.T) {
	t.Run("payload over read limit returns error", func(t *testing.T) {
		prevLimit := maxRemoteOpenReadBytes
		maxRemoteOpenReadBytes = 4
		t.Cleanup(func() {
			maxRemoteOpenReadBytes = prevLimit
		})

		backend := newTestS3Backend(t, &fakeS3Client{
			getFn: func(context.Context, *s3.GetObjectInput) (*s3.GetObjectOutput, error) {
				return &s3.GetObjectOutput{
					Body:          io.NopCloser(bytes.NewReader([]byte("payload"))),
					ContentLength: aws.Int64(7),
				}, nil
			},
		})

		_, err := backend.Open(nil, ObjectRef{ObjectKey: "segment.ts"})
		if err == nil || !strings.Contains(err.Error(), "exceeds read limit") {
			t.Fatalf("Open() error = %v, want read limit violation", err)
		}
	})

	notFoundBackend := newTestS3Backend(t, &fakeS3Client{
		getFn: func(context.Context, *s3.GetObjectInput) (*s3.GetObjectOutput, error) {
			return nil, &testAPIError{code: "NoSuchKey", msg: "not found", status: 404}
		},
	})
	if _, err := notFoundBackend.Open(nil, ObjectRef{ObjectKey: "segment.ts"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Open() error = %v, want ErrNotFound", err)
	}

	modTime := time.Date(2026, 4, 7, 12, 34, 0, 0, time.UTC)
	okBackend := newTestS3Backend(t, &fakeS3Client{
		getFn: func(context.Context, *s3.GetObjectInput) (*s3.GetObjectOutput, error) {
			contentType := "video/MP2T"
			return &s3.GetObjectOutput{
				Body:          io.NopCloser(bytes.NewReader([]byte("payload"))),
				ContentLength: aws.Int64(7),
				ContentType:   &contentType,
				LastModified:  &modTime,
			}, nil
		},
	})

	obj, err := okBackend.Open(nil, ObjectRef{ObjectKey: "segment.ts"})
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	if obj == nil || obj.Size != 7 || obj.ContentType != "video/MP2T" || !obj.ModTime.Equal(modTime) {
		t.Fatalf("Open() object = %+v", obj)
	}
}

func TestS3BackendPut(t *testing.T) {
	putCalls := 0
	headCalls := 0
	modTime := time.Date(2026, 4, 7, 10, 0, 0, 0, time.UTC)
	backend := newTestS3Backend(t, &fakeS3Client{
		putFn: func(context.Context, *s3.PutObjectInput) (*s3.PutObjectOutput, error) {
			putCalls++
			return &s3.PutObjectOutput{}, nil
		},
		headFn: func(context.Context, *s3.HeadObjectInput) (*s3.HeadObjectOutput, error) {
			headCalls++
			contentType := "video/MP2T"
			etag := "\"etag-1\""
			return &s3.HeadObjectOutput{
				ContentLength: aws.Int64(7),
				LastModified:  &modTime,
				ContentType:   &contentType,
				ETag:          &etag,
			}, nil
		},
	})

	stat, err := backend.Put(nil, ObjectRef{ObjectKey: "segment.ts"}, bytes.NewReader([]byte("payload")), PutMeta{ContentType: "video/MP2T"})
	if err != nil {
		t.Fatalf("Put() error = %v", err)
	}
	if stat.Size != 7 || stat.ContentType != "video/MP2T" || stat.ETag != "etag-1" {
		t.Fatalf("Put() stat = %+v", stat)
	}
	if putCalls != 1 || headCalls != 1 {
		t.Fatalf("unexpected call counts: put=%d head=%d", putCalls, headCalls)
	}
}

func TestS3BackendStat(t *testing.T) {
	backend := newTestS3Backend(t, &fakeS3Client{
		headFn: func(context.Context, *s3.HeadObjectInput) (*s3.HeadObjectOutput, error) {
			return nil, &testAPIError{code: "NotFound", msg: "missing", status: 404}
		},
	})
	if _, err := backend.Stat(nil, ObjectRef{ObjectKey: "segment.ts"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Stat() error = %v, want ErrNotFound", err)
	}
}

func TestS3BackendDelete(t *testing.T) {
	t.Run("existing object deleted", func(t *testing.T) {
		backend := newTestS3Backend(t, &fakeS3Client{
			headFn: func(context.Context, *s3.HeadObjectInput) (*s3.HeadObjectOutput, error) {
				return &s3.HeadObjectOutput{ContentLength: aws.Int64(1)}, nil
			},
			deleteFn: func(context.Context, *s3.DeleteObjectInput) (*s3.DeleteObjectOutput, error) {
				return &s3.DeleteObjectOutput{}, nil
			},
		})
		if err := backend.Delete(nil, ObjectRef{ObjectKey: "segment.ts"}); err != nil {
			t.Fatalf("Delete() error = %v", err)
		}
	})

	t.Run("missing object", func(t *testing.T) {
		backend := newTestS3Backend(t, &fakeS3Client{
			headFn: func(context.Context, *s3.HeadObjectInput) (*s3.HeadObjectOutput, error) {
				return nil, &testAPIError{code: "NoSuchKey", msg: "missing", status: 404}
			},
		})
		if err := backend.Delete(nil, ObjectRef{ObjectKey: "segment.ts"}); !errors.Is(err, ErrNotFound) {
			t.Fatalf("Delete() error = %v, want ErrNotFound", err)
		}
	})
}

func TestS3BackendRetryableClassificationMatrix(t *testing.T) {
	cases := []struct {
		name          string
		putErr        error
		expectRetry   bool
		expectErrPart string
	}{
		{
			name:          "network timeout is retryable",
			putErr:        &testNetError{msg: "read timeout", timeout: true},
			expectRetry:   true,
			expectErrPart: "read timeout",
		},
		{
			name:          "throttle status is retryable",
			putErr:        &testAPIError{code: "SlowDown", msg: "slow down", status: 429},
			expectRetry:   true,
			expectErrPart: "slow down",
		},
		{
			name:          "service unavailable is retryable",
			putErr:        &testAPIError{code: "ServiceUnavailable", msg: "service unavailable", status: 503},
			expectRetry:   true,
			expectErrPart: "service unavailable",
		},
		{
			name:          "access denied is non-retryable",
			putErr:        &testAPIError{code: "AccessDenied", msg: "denied", status: 403},
			expectRetry:   false,
			expectErrPart: "denied",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			backend := newTestS3Backend(t, &fakeS3Client{
				putFn: func(context.Context, *s3.PutObjectInput) (*s3.PutObjectOutput, error) {
					return nil, tc.putErr
				},
				headFn: func(context.Context, *s3.HeadObjectInput) (*s3.HeadObjectOutput, error) {
					return nil, &testAPIError{code: "NoSuchKey", msg: "missing", status: 404}
				},
			})

			_, err := backend.Put(nil, ObjectRef{ObjectKey: "segment.ts"}, bytes.NewReader([]byte("payload")), PutMeta{})
			if err == nil {
				t.Fatal("Put() expected error")
			}
			if got := IsRetryable(err); got != tc.expectRetry {
				t.Fatalf("IsRetryable(Put err) = %v, want %v (err=%v)", got, tc.expectRetry, err)
			}
			if !strings.Contains(err.Error(), `s3 backend "archive-s3" put "archive/segment.ts" failed`) {
				t.Fatalf("error missing backend/operation context: %v", err)
			}
			if !strings.Contains(strings.ToLower(err.Error()), strings.ToLower(tc.expectErrPart)) {
				t.Fatalf("error missing original context %q: %v", tc.expectErrPart, err)
			}
		})
	}
}

func TestS3BackendPutAmbiguousFailureHeadRecovery(t *testing.T) {
	putCalls := 0
	headCalls := 0
	backend := newTestS3Backend(t, &fakeS3Client{
		putFn: func(context.Context, *s3.PutObjectInput) (*s3.PutObjectOutput, error) {
			putCalls++
			return nil, io.ErrUnexpectedEOF
		},
		headFn: func(context.Context, *s3.HeadObjectInput) (*s3.HeadObjectOutput, error) {
			headCalls++
			contentType := "video/MP2T"
			return &s3.HeadObjectOutput{
				ContentLength: aws.Int64(7),
				ContentType:   &contentType,
			}, nil
		},
	})

	stat, err := backend.Put(nil, ObjectRef{ObjectKey: "segment.ts"}, bytes.NewReader([]byte("payload")), PutMeta{ContentType: "video/MP2T"})
	if err != nil {
		t.Fatalf("Put() error = %v", err)
	}
	if stat.Size != 7 {
		t.Fatalf("Put() stat.Size = %d, want 7", stat.Size)
	}
	if putCalls != 1 || headCalls != 1 {
		t.Fatalf("unexpected call counts: put=%d head=%d", putCalls, headCalls)
	}
}

func TestS3BackendPutPermanentFailureNotRetryable(t *testing.T) {
	headCalls := 0
	backend := newTestS3Backend(t, &fakeS3Client{
		putFn: func(context.Context, *s3.PutObjectInput) (*s3.PutObjectOutput, error) {
			return nil, &testAPIError{code: "AccessDenied", msg: "permission denied", status: 403}
		},
		headFn: func(context.Context, *s3.HeadObjectInput) (*s3.HeadObjectOutput, error) {
			headCalls++
			contentType := "video/MP2T"
			return &s3.HeadObjectOutput{
				ContentLength: aws.Int64(7),
				ContentType:   &contentType,
			}, nil
		},
	})

	_, err := backend.Put(nil, ObjectRef{ObjectKey: "segment.ts"}, bytes.NewReader([]byte("payload")), PutMeta{ContentType: "video/MP2T"})
	if err == nil {
		t.Fatal("Put() expected permission error")
	}
	if IsRetryable(err) {
		t.Fatalf("Put() error should be non-retryable: %v", err)
	}
	if headCalls != 0 {
		t.Fatalf("HEAD reconciliation should not run for permanent failures, got %d calls", headCalls)
	}
	if !strings.Contains(err.Error(), `s3 backend "archive-s3" put "archive/segment.ts" failed`) {
		t.Fatalf("error missing backend/operation context: %v", err)
	}
	if !strings.Contains(strings.ToLower(err.Error()), "permission denied") {
		t.Fatalf("error missing original failure details: %v", err)
	}
}
