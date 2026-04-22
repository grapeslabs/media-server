package archivestorage

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"path"
	"strings"
	"time"

	"videostream/internal/config"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/smithy-go"
)

const defaultS3Region = "us-east-1"

type s3API interface {
	GetObject(ctx context.Context, params *s3.GetObjectInput, optFns ...func(*s3.Options)) (*s3.GetObjectOutput, error)
	PutObject(ctx context.Context, params *s3.PutObjectInput, optFns ...func(*s3.Options)) (*s3.PutObjectOutput, error)
	HeadObject(ctx context.Context, params *s3.HeadObjectInput, optFns ...func(*s3.Options)) (*s3.HeadObjectOutput, error)
	DeleteObject(ctx context.Context, params *s3.DeleteObjectInput, optFns ...func(*s3.Options)) (*s3.DeleteObjectOutput, error)
}

type S3Backend struct {
	name   string
	bucket string
	prefix string
	client s3API
}

type readSeekCloser struct {
	*bytes.Reader
}

func (r *readSeekCloser) Close() error {
	return nil
}

func NewS3BackendFromConfig(cfg config.StorageBackendConfig) (*S3Backend, error) {
	return newS3BackendFromConfigWithClientFactory(cfg, newS3ClientFromConfig)
}

func newS3BackendFromConfigWithClientFactory(cfg config.StorageBackendConfig, factory func(config.StorageBackendConfig) (s3API, error)) (*S3Backend, error) {
	name := strings.TrimSpace(cfg.Name)
	if name == "" {
		return nil, fmt.Errorf("name is required")
	}
	if strings.ToLower(strings.TrimSpace(cfg.Type)) != "s3" {
		return nil, fmt.Errorf("backend %q: type must be s3", name)
	}
	if strings.TrimSpace(cfg.Endpoint) == "" {
		return nil, fmt.Errorf("backend %q: endpoint is required for s3", name)
	}
	if strings.TrimSpace(cfg.Bucket) == "" {
		return nil, fmt.Errorf("backend %q: bucket is required for s3", name)
	}
	if strings.TrimSpace(cfg.AccessKeyID) == "" {
		return nil, fmt.Errorf("backend %q: access_key_id is required for s3", name)
	}
	if strings.TrimSpace(cfg.SecretAccessKey) == "" {
		return nil, fmt.Errorf("backend %q: secret_access_key is required for s3", name)
	}

	prefix, err := normalizeS3PathPrefix(cfg.Prefix)
	if err != nil {
		return nil, fmt.Errorf("backend %q: invalid prefix: %w", name, err)
	}
	if factory == nil {
		return nil, fmt.Errorf("backend %q: nil s3 client factory", name)
	}
	client, err := factory(cfg)
	if err != nil {
		return nil, fmt.Errorf("backend %q: s3 client init: %w", name, err)
	}

	return &S3Backend{
		name:   name,
		bucket: strings.TrimSpace(cfg.Bucket),
		prefix: prefix,
		client: client,
	}, nil
}

func newS3ClientFromConfig(cfg config.StorageBackendConfig) (s3API, error) {
	endpoint, err := normalizeS3Endpoint(cfg.Endpoint, cfg.UseSSL)
	if err != nil {
		return nil, err
	}
	region := strings.TrimSpace(cfg.Region)
	if region == "" {
		region = defaultS3Region
	}

	awsCfg := aws.Config{
		Region: region,
		Credentials: aws.NewCredentialsCache(
			credentials.NewStaticCredentialsProvider(
				strings.TrimSpace(cfg.AccessKeyID),
				strings.TrimSpace(cfg.SecretAccessKey),
				"",
			),
		),
		EndpointResolverWithOptions: aws.EndpointResolverWithOptionsFunc(func(service, resolvedRegion string, options ...interface{}) (aws.Endpoint, error) {
			if service == s3.ServiceID {
				return aws.Endpoint{
					URL:               endpoint,
					HostnameImmutable: true,
				}, nil
			}
			return aws.Endpoint{}, &aws.EndpointNotFoundError{}
		}),
	}

	client := s3.NewFromConfig(awsCfg, func(opts *s3.Options) {
		opts.UsePathStyle = true
	})
	return client, nil
}

func normalizeS3Endpoint(raw string, useSSL bool) (string, error) {
	endpoint := strings.TrimSpace(raw)
	if endpoint == "" {
		return "", fmt.Errorf("empty endpoint")
	}
	if !strings.Contains(endpoint, "://") {
		scheme := "http://"
		if useSSL {
			scheme = "https://"
		}
		endpoint = scheme + endpoint
	}
	parsed, err := url.Parse(endpoint)
	if err != nil {
		return "", fmt.Errorf("parse endpoint: %w", err)
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return "", fmt.Errorf("unsupported endpoint scheme %q", parsed.Scheme)
	}
	if parsed.Host == "" {
		return "", fmt.Errorf("endpoint host is required")
	}
	parsed.Path = strings.TrimRight(parsed.Path, "/")
	parsed.RawPath = strings.TrimRight(parsed.RawPath, "/")
	return parsed.String(), nil
}

func normalizeS3PathPrefix(raw string) (string, error) {
	prefix := strings.TrimSpace(raw)
	if prefix == "" {
		return "", nil
	}
	normalized, err := normalizeS3Path(prefix)
	if err != nil {
		return "", err
	}
	return strings.Trim(normalized, "/"), nil
}

func normalizeS3Path(raw string) (string, error) {
	value := strings.TrimSpace(raw)
	if value == "" {
		return "", fmt.Errorf("empty object key")
	}
	value = strings.ReplaceAll(value, "\\", "/")
	if strings.ContainsRune(value, '\u0000') {
		return "", fmt.Errorf("object key contains invalid null byte")
	}
	clean := path.Clean(value)
	clean = strings.TrimPrefix(clean, "./")
	clean = strings.TrimPrefix(clean, "/")
	if clean == "" || clean == "." {
		return "", fmt.Errorf("empty object key")
	}
	if clean == ".." || strings.HasPrefix(clean, "../") {
		return "", fmt.Errorf("object key traversal is forbidden")
	}
	return clean, nil
}

func (b *S3Backend) Name() string {
	return b.name
}

func (b *S3Backend) normalizeObjectKey(ref ObjectRef) (string, error) {
	raw := strings.TrimSpace(ref.ObjectKey)
	if raw == "" {
		raw = strings.TrimSpace(ref.RelativePath)
	}
	if strings.HasPrefix(raw, "/") {
		return "", fmt.Errorf("absolute object key is forbidden")
	}
	key, err := normalizeS3Path(raw)
	if err != nil {
		return "", err
	}
	return joinRemotePrefix(b.prefix, key), nil
}

func (b *S3Backend) Open(sc *config.StreamConfig, ref ObjectRef) (*SegmentObject, error) {
	_ = sc
	if b == nil || b.client == nil {
		return nil, fmt.Errorf("s3 backend is not initialized")
	}

	key, err := b.normalizeObjectKey(ref)
	if err != nil {
		return nil, err
	}
	output, err := b.client.GetObject(context.Background(), &s3.GetObjectInput{
		Bucket: aws.String(b.bucket),
		Key:    aws.String(key),
	})
	if err != nil {
		if isS3NotFound(err) {
			return nil, ErrNotFound
		}
		return nil, b.wrapS3Error("open", key, err)
	}
	defer output.Body.Close()

	if output.ContentLength != nil {
		if err := validateRemotePayloadSize(*output.ContentLength); err != nil {
			return nil, b.wrapS3Error("open", key, err)
		}
	}

	body, err := readRemotePayloadBounded(output.Body)
	if err != nil {
		return nil, b.wrapS3Error("open", key, err)
	}

	contentType := ""
	if output.ContentType != nil {
		contentType = strings.TrimSpace(*output.ContentType)
	}
	modTime := time.Time{}
	if output.LastModified != nil {
		modTime = *output.LastModified
	}
	size := int64(len(body))
	if output.ContentLength != nil && *output.ContentLength > 0 {
		size = *output.ContentLength
	}

	return &SegmentObject{
		Name:        path.Base(key),
		Size:        size,
		ModTime:     modTime,
		ContentType: contentType,
		Reader:      &readSeekCloser{Reader: bytes.NewReader(body)},
	}, nil
}

func (b *S3Backend) Put(sc *config.StreamConfig, ref ObjectRef, r io.Reader, meta PutMeta) (ObjectStat, error) {
	_ = sc
	if b == nil || b.client == nil {
		return ObjectStat{}, fmt.Errorf("s3 backend is not initialized")
	}
	if r == nil {
		return ObjectStat{}, fmt.Errorf("nil reader")
	}

	key, err := b.normalizeObjectKey(ref)
	if err != nil {
		return ObjectStat{}, err
	}

	input := &s3.PutObjectInput{
		Bucket: aws.String(b.bucket),
		Key:    aws.String(key),
		Body:   r,
	}
	contentType := strings.TrimSpace(meta.ContentType)
	if contentType != "" {
		input.ContentType = aws.String(contentType)
	}

	expectedSize, hasExpectedSize := detectReaderSize(r)
	_, err = b.client.PutObject(context.Background(), input)
	if err != nil {
		if hasExpectedSize && shouldVerifyPutAfterFailure(err) {
			if stat, headErr := b.headObject(context.Background(), key); headErr == nil && stat.Size == expectedSize {
				if stat.ContentType == "" {
					stat.ContentType = contentType
				}
				return stat, nil
			}
		}
		return ObjectStat{}, b.wrapS3Error("put", key, err)
	}

	stat, err := b.headObject(context.Background(), key)
	if err != nil {
		return ObjectStat{
			BackendName: b.name,
			ObjectKey:   key,
			Size:        expectedSize,
			ContentType: contentType,
		}, nil
	}
	if stat.ContentType == "" {
		stat.ContentType = contentType
	}
	return stat, nil
}

func (b *S3Backend) Stat(sc *config.StreamConfig, ref ObjectRef) (ObjectStat, error) {
	_ = sc
	if b == nil || b.client == nil {
		return ObjectStat{}, fmt.Errorf("s3 backend is not initialized")
	}

	key, err := b.normalizeObjectKey(ref)
	if err != nil {
		return ObjectStat{}, err
	}
	return b.headObject(context.Background(), key)
}

func (b *S3Backend) Delete(sc *config.StreamConfig, ref ObjectRef) error {
	_ = sc
	if b == nil || b.client == nil {
		return fmt.Errorf("s3 backend is not initialized")
	}

	key, err := b.normalizeObjectKey(ref)
	if err != nil {
		return err
	}

	if _, err := b.headObject(context.Background(), key); err != nil {
		if errors.Is(err, ErrNotFound) {
			return ErrNotFound
		}
		return err
	}
	if _, err := b.client.DeleteObject(context.Background(), &s3.DeleteObjectInput{
		Bucket: aws.String(b.bucket),
		Key:    aws.String(key),
	}); err != nil {
		if isS3NotFound(err) {
			return ErrNotFound
		}
		return b.wrapS3Error("delete", key, err)
	}
	return nil
}

func (b *S3Backend) headObject(ctx context.Context, key string) (ObjectStat, error) {
	output, err := b.client.HeadObject(ctx, &s3.HeadObjectInput{
		Bucket: aws.String(b.bucket),
		Key:    aws.String(key),
	})
	if err != nil {
		if isS3NotFound(err) {
			return ObjectStat{}, ErrNotFound
		}
		return ObjectStat{}, b.wrapS3Error("stat", key, err)
	}

	size := int64(0)
	if output.ContentLength != nil {
		size = *output.ContentLength
	}
	stat := ObjectStat{
		BackendName: b.name,
		ObjectKey:   key,
		Size:        size,
	}
	if output.LastModified != nil {
		stat.ModTime = *output.LastModified
	}
	if output.ContentType != nil {
		stat.ContentType = strings.TrimSpace(*output.ContentType)
	}
	if output.ETag != nil {
		stat.ETag = strings.Trim(*output.ETag, "\"")
	}
	return stat, nil
}

func (b *S3Backend) wrapS3Error(op string, key string, err error) error {
	classified := WrapRetryable(err, isRetryableS3Error(err))
	return fmt.Errorf("s3 backend %q %s %q failed: %w", b.name, op, key, classified)
}

func isS3NotFound(err error) bool {
	if err == nil {
		return false
	}
	var statusErr interface{ HTTPStatusCode() int }
	if errors.As(err, &statusErr) && statusErr.HTTPStatusCode() == 404 {
		return true
	}
	var apiErr smithy.APIError
	if errors.As(err, &apiErr) {
		code := strings.ToLower(strings.TrimSpace(apiErr.ErrorCode()))
		switch code {
		case "notfound", "nosuchkey", "nosuchbucket", "404", "no_such_key":
			return true
		}
	}
	return false
}

func isRetryableS3Error(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	if errors.Is(err, io.ErrUnexpectedEOF) {
		return true
	}
	var networkErr net.Error
	if errors.As(err, &networkErr) && (networkErr.Timeout() || networkErr.Temporary()) {
		return true
	}

	var statusErr interface{ HTTPStatusCode() int }
	if errors.As(err, &statusErr) {
		status := statusErr.HTTPStatusCode()
		if status == 408 || status == 429 || status >= 500 {
			return true
		}
	}

	var apiErr smithy.APIError
	if errors.As(err, &apiErr) {
		code := strings.ToLower(strings.TrimSpace(apiErr.ErrorCode()))
		if strings.Contains(code, "throttl") ||
			strings.Contains(code, "slowdown") ||
			strings.Contains(code, "timeout") ||
			strings.Contains(code, "requestlimitexceeded") ||
			strings.Contains(code, "serviceunavailable") ||
			strings.Contains(code, "internalerror") {
			return true
		}
	}
	return false
}

func shouldVerifyPutAfterFailure(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	if errors.Is(err, io.ErrUnexpectedEOF) {
		return true
	}

	var networkErr net.Error
	if errors.As(err, &networkErr) {
		return networkErr.Timeout() || networkErr.Temporary()
	}

	var statusErr interface{ HTTPStatusCode() int }
	if errors.As(err, &statusErr) {
		status := statusErr.HTTPStatusCode()
		return status == 408 || status >= 500
	}

	var apiErr smithy.APIError
	if errors.As(err, &apiErr) {
		code := strings.ToLower(strings.TrimSpace(apiErr.ErrorCode()))
		if strings.Contains(code, "timeout") ||
			strings.Contains(code, "requestlimitexceeded") ||
			strings.Contains(code, "serviceunavailable") ||
			strings.Contains(code, "internalerror") {
			return true
		}
	}

	return false
}

func detectReaderSize(r io.Reader) (int64, bool) {
	type lenReader interface {
		Len() int
	}
	if lr, ok := r.(lenReader); ok {
		return int64(lr.Len()), true
	}

	if rs, ok := r.(io.ReadSeeker); ok {
		current, err := rs.Seek(0, io.SeekCurrent)
		if err != nil {
			return 0, false
		}
		end, err := rs.Seek(0, io.SeekEnd)
		if err != nil {
			_, _ = rs.Seek(current, io.SeekStart)
			return 0, false
		}
		_, _ = rs.Seek(current, io.SeekStart)
		return end - current, true
	}
	return 0, false
}
