package archivestorage

import (
	"bytes"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/textproto"
	"os"
	"path"
	"strconv"
	"strings"
	"time"

	"videostream/internal/config"

	"github.com/jlaffaye/ftp"
)

const (
	defaultFTPPort        = 21
	defaultFTPDialTimeout = 15 * time.Second
)

type ftpDialMode string

const (
	ftpDialModePlain       ftpDialMode = "plain"
	ftpDialModeExplicitTLS ftpDialMode = "explicit_tls"
)

type ftpClient interface {
	Login(user string, password string) error
	Retr(path string) (io.ReadCloser, error)
	Stor(path string, r io.Reader) error
	Rename(from string, to string) error
	Delete(path string) error
	MakeDir(path string) error
	RemoveDir(path string) error
	FileSize(path string) (int64, error)
	GetTime(path string) (time.Time, error)
	NoOp() error
	Quit() error
}

type ftpSessionFactory func() (ftpClient, func(), error)

type ftpPooledSession struct {
	client  ftpClient
	closeFn func()
}

type ftpClientAdapter struct {
	client *ftp.ServerConn
}

func (a *ftpClientAdapter) Login(user string, password string) error {
	return a.client.Login(user, password)
}

func (a *ftpClientAdapter) Retr(path string) (io.ReadCloser, error) {
	return a.client.Retr(path)
}

func (a *ftpClientAdapter) Stor(path string, r io.Reader) error {
	return a.client.Stor(path, r)
}

func (a *ftpClientAdapter) Rename(from string, to string) error {
	return a.client.Rename(from, to)
}

func (a *ftpClientAdapter) Delete(path string) error {
	return a.client.Delete(path)
}

func (a *ftpClientAdapter) MakeDir(path string) error {
	return a.client.MakeDir(path)
}

func (a *ftpClientAdapter) RemoveDir(path string) error {
	return a.client.RemoveDir(path)
}

func (a *ftpClientAdapter) FileSize(path string) (int64, error) {
	return a.client.FileSize(path)
}

func (a *ftpClientAdapter) GetTime(path string) (time.Time, error) {
	return a.client.GetTime(path)
}

func (a *ftpClientAdapter) NoOp() error {
	return a.client.NoOp()
}

func (a *ftpClientAdapter) Quit() error {
	return a.client.Quit()
}

type FTPBackend struct {
	name     string
	host     string
	port     int
	username string
	password string
	basePath string

	dialMode  ftpDialMode
	tlsConfig *tls.Config

	sessionFactory ftpSessionFactory
	sessionPool    chan ftpPooledSession
}

func NewFTPBackendFromConfig(cfg config.StorageBackendConfig) (*FTPBackend, error) {
	return newFTPBackendFromConfigWithSessionFactory(cfg, nil)
}

func newFTPBackendFromConfigWithSessionFactory(cfg config.StorageBackendConfig, factory ftpSessionFactory) (*FTPBackend, error) {
	name := strings.TrimSpace(cfg.Name)
	if name == "" {
		return nil, fmt.Errorf("name is required")
	}
	if strings.ToLower(strings.TrimSpace(cfg.Type)) != "ftp" {
		return nil, fmt.Errorf("backend %q: type must be ftp", name)
	}

	host := strings.TrimSpace(cfg.Host)
	if host == "" {
		return nil, fmt.Errorf("backend %q: host is required for ftp", name)
	}
	username := strings.TrimSpace(cfg.Username)
	if username == "" {
		return nil, fmt.Errorf("backend %q: username is required for ftp", name)
	}
	password := strings.TrimSpace(cfg.Password)
	if password == "" {
		return nil, fmt.Errorf("backend %q: password is required for ftp", name)
	}

	basePath, err := normalizeFTPBasePath(cfg.BasePath)
	if err != nil {
		return nil, fmt.Errorf("backend %q: invalid base_path: %w", name, err)
	}

	port := cfg.Port
	if port == 0 {
		port = defaultFTPPort
	}
	if port <= 0 || port > 65535 {
		return nil, fmt.Errorf("backend %q: port must be in range [1..65535]", name)
	}

	dialMode := ftpDialModePlain
	var tlsConfig *tls.Config
	if cfg.UseTLS {
		dialMode = ftpDialModeExplicitTLS
		tlsConfig = &tls.Config{
			ServerName: host,
			MinVersion: tls.VersionTLS12,
		}
	}

	poolSize := cfg.MaxConcurrentUploads
	var sessionPool chan ftpPooledSession
	if poolSize > 0 {
		sessionPool = make(chan ftpPooledSession, poolSize)
	}

	backend := &FTPBackend{
		name:           name,
		host:           host,
		port:           port,
		username:       username,
		password:       password,
		basePath:       basePath,
		dialMode:       dialMode,
		tlsConfig:      tlsConfig,
		sessionPool:    sessionPool,
		sessionFactory: factory,
	}
	if backend.sessionFactory == nil {
		backend.sessionFactory = backend.defaultSessionFactory()
	}
	return backend, nil
}

func normalizeFTPBasePath(raw string) (string, error) {
	basePath := strings.TrimSpace(raw)
	if basePath == "" {
		return "", nil
	}
	normalized, err := normalizeS3Path(basePath)
	if err != nil {
		return "", err
	}
	return strings.Trim(normalized, "/"), nil
}

func (b *FTPBackend) defaultSessionFactory() ftpSessionFactory {
	return func() (ftpClient, func(), error) {
		address := net.JoinHostPort(strings.TrimSpace(b.host), strconv.Itoa(b.port))
		options := []ftp.DialOption{
			ftp.DialWithTimeout(defaultFTPDialTimeout),
		}
		if b.dialMode == ftpDialModeExplicitTLS {
			tlsConfig := b.tlsConfig
			if tlsConfig == nil {
				tlsConfig = &tls.Config{
					ServerName: b.host,
					MinVersion: tls.VersionTLS12,
				}
			}
			options = append(options, ftp.DialWithExplicitTLS(tlsConfig))
		}

		client, err := ftp.Dial(address, options...)
		if err != nil {
			return nil, nil, err
		}
		if err := client.Login(b.username, b.password); err != nil {
			_ = client.Quit()
			return nil, nil, err
		}
		closeFn := func() {
			_ = client.Quit()
		}
		return &ftpClientAdapter{client: client}, closeFn, nil
	}
}

func (b *FTPBackend) Name() string {
	return b.name
}

func (b *FTPBackend) normalizeObjectKey(ref ObjectRef) (string, error) {
	return normalizeBackendObjectKey(b.basePath, ref)
}

func (b *FTPBackend) Open(sc *config.StreamConfig, ref ObjectRef) (*SegmentObject, error) {
	_ = sc

	key, err := b.normalizeObjectKey(ref)
	if err != nil {
		return nil, err
	}

	client, releaseFn, err := b.openSession()
	if err != nil {
		return nil, b.wrapFTPError("open", key, err)
	}
	reuseSession := true
	defer func() {
		releaseFn(reuseSession)
	}()

	reader, err := client.Retr(key)
	if err != nil {
		if isFTPNotFound(err) {
			return nil, ErrNotFound
		}
		wrapped := b.wrapFTPError("open", key, err)
		reuseSession = !IsRetryable(wrapped)
		return nil, wrapped
	}
	payload, readErr := readRemotePayloadBounded(reader)
	closeErr := reader.Close()
	if readErr == nil {
		readErr = closeErr
	}
	if readErr != nil {
		wrapped := b.wrapFTPError("open", key, readErr)
		reuseSession = !IsRetryable(wrapped)
		return nil, wrapped
	}

	stat, err := b.statWithClient(client, key)
	size := int64(len(payload))
	modTime := time.Time{}
	contentType := ""
	if err == nil {
		if stat.Size > 0 || (stat.Size == 0 && len(payload) == 0) {
			size = stat.Size
		}
		modTime = stat.ModTime
		contentType = stat.ContentType
	}

	return &SegmentObject{
		Name:        path.Base(key),
		Size:        size,
		ModTime:     modTime,
		ContentType: contentType,
		Reader: &readSeekCloser{
			Reader: bytes.NewReader(payload),
		},
	}, nil
}

func (b *FTPBackend) Put(sc *config.StreamConfig, ref ObjectRef, r io.Reader, meta PutMeta) (ObjectStat, error) {
	_ = sc
	if r == nil {
		return ObjectStat{}, fmt.Errorf("nil reader")
	}

	key, err := b.normalizeObjectKey(ref)
	if err != nil {
		return ObjectStat{}, err
	}

	client, releaseFn, err := b.openSession()
	if err != nil {
		return ObjectStat{}, b.wrapFTPError("put", key, err)
	}
	reuseSession := true
	defer func() {
		releaseFn(reuseSession)
	}()

	if err := b.ensureParentDirectories(client, key); err != nil {
		wrapped := b.wrapFTPError("put", key, err)
		reuseSession = !IsRetryable(wrapped)
		return ObjectStat{}, wrapped
	}

	contentType := strings.TrimSpace(meta.ContentType)
	tempKey := b.tempObjectKey(key)
	expectedSize, hasExpectedSize := detectReaderSize(r)
	if err := client.Stor(tempKey, r); err != nil {
		b.cleanupTempObject(client, tempKey)
		if hasExpectedSize && shouldVerifyFTPPutAfterFailure(err) {
			if stat, ok := b.recoverPutAfterFailure(client, key, expectedSize, contentType); ok {
				return stat, nil
			}
		}
		wrapped := b.wrapFTPError("put", key, err)
		reuseSession = !IsRetryable(wrapped)
		return ObjectStat{}, wrapped
	}

	if err := client.Rename(tempKey, key); err != nil {
		b.cleanupTempObject(client, tempKey)
		if hasExpectedSize && shouldVerifyFTPPutAfterFailure(err) {
			if stat, ok := b.recoverPutAfterFailure(client, key, expectedSize, contentType); ok {
				return stat, nil
			}
		}
		wrapped := b.wrapFTPError("put", key, err)
		reuseSession = !IsRetryable(wrapped)
		return ObjectStat{}, wrapped
	}

	stat, err := b.statWithClient(client, key)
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

func (b *FTPBackend) Stat(sc *config.StreamConfig, ref ObjectRef) (ObjectStat, error) {
	_ = sc

	key, err := b.normalizeObjectKey(ref)
	if err != nil {
		return ObjectStat{}, err
	}

	client, releaseFn, err := b.openSession()
	if err != nil {
		return ObjectStat{}, b.wrapFTPError("stat", key, err)
	}
	reuseSession := true
	defer func() {
		releaseFn(reuseSession)
	}()

	stat, statErr := b.statWithClient(client, key)
	if statErr != nil {
		reuseSession = !IsRetryable(statErr)
	}
	return stat, statErr
}

func (b *FTPBackend) Delete(sc *config.StreamConfig, ref ObjectRef) error {
	_ = sc

	key, err := b.normalizeObjectKey(ref)
	if err != nil {
		return err
	}

	var lastErr error
	for attempt := 0; attempt < 2; attempt++ {
		client, releaseFn, err := b.openSession()
		if err != nil {
			return b.wrapFTPError("delete", key, err)
		}

		reuseSession := true
		delErr := b.deleteWithClient(client, key)
		if delErr == nil {
			if pruneErr := b.pruneEmptyParentDirs(client, key); pruneErr != nil && IsRetryable(pruneErr) {
				reuseSession = false
			}
		}
		if delErr != nil && IsRetryable(delErr) {
			reuseSession = false
		}
		releaseFn(reuseSession)

		if delErr == nil {
			return nil
		}
		if errors.Is(delErr, ErrNotFound) {
			return ErrNotFound
		}
		if attempt == 0 && IsRetryable(delErr) {
			lastErr = delErr
			continue
		}
		return delErr
	}
	return lastErr
}

func (b *FTPBackend) openSession() (ftpClient, func(bool), error) {
	if b == nil || b.sessionFactory == nil {
		return nil, nil, fmt.Errorf("ftp backend is not initialized")
	}
	if b.sessionPool != nil {
		for {
			select {
			case session := <-b.sessionPool:
				if session.client == nil {
					if session.closeFn != nil {
						session.closeFn()
					}
					continue
				}
				if session.closeFn == nil {
					session.closeFn = func() {}
				}
				if !b.isSessionHealthy(session.client) {
					session.closeFn()
					continue
				}
				return session.client, b.wrapSessionRelease(session.client, session.closeFn), nil
			default:
				goto createFresh
			}
		}
	}

createFresh:
	client, closeFn, err := b.sessionFactory()
	if err != nil {
		return nil, nil, err
	}
	if closeFn == nil {
		closeFn = func() {}
	}
	return client, b.wrapSessionRelease(client, closeFn), nil
}

func (b *FTPBackend) isSessionHealthy(client ftpClient) bool {
	if client == nil {
		return false
	}
	if err := client.NoOp(); err != nil {
		return false
	}
	return true
}

func (b *FTPBackend) wrapSessionRelease(client ftpClient, closeFn func()) func(bool) {
	return func(reuse bool) {
		if client == nil {
			closeFn()
			return
		}
		if !reuse || b.sessionPool == nil {
			closeFn()
			return
		}
		select {
		case b.sessionPool <- ftpPooledSession{client: client, closeFn: closeFn}:
		default:
			closeFn()
		}
	}
}

func (b *FTPBackend) tempObjectKey(finalKey string) string {
	return tempUploadObjectKey(finalKey)
}

func (b *FTPBackend) ensureParentDirectories(client ftpClient, key string) error {
	if client == nil {
		return fmt.Errorf("nil ftp client")
	}
	parentDir := strings.Trim(path.Dir(key), "/")
	if parentDir == "" || parentDir == "." {
		return nil
	}

	parts := strings.Split(parentDir, "/")
	current := ""
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part == "" || part == "." {
			continue
		}
		if current == "" {
			current = part
		} else {
			current += "/" + part
		}
		if err := client.MakeDir(current); err != nil && !isFTPDirectoryExists(err) {
			return err
		}
	}
	return nil
}

func (b *FTPBackend) cleanupTempObject(client ftpClient, tempKey string) {
	if client == nil || strings.TrimSpace(tempKey) == "" {
		return
	}
	if err := client.Delete(tempKey); err != nil && !isFTPNotFound(err) {
		return
	}
}

func (b *FTPBackend) recoverPutAfterFailure(client ftpClient, key string, expectedSize int64, contentType string) (ObjectStat, bool) {
	if client == nil || expectedSize < 0 {
		return ObjectStat{}, false
	}
	stat, err := b.statWithClient(client, key)
	if err != nil {
		return ObjectStat{}, false
	}
	if stat.Size != expectedSize {
		return ObjectStat{}, false
	}
	if stat.ContentType == "" {
		stat.ContentType = contentType
	}
	return stat, true
}

func (b *FTPBackend) deleteWithClient(client ftpClient, key string) error {
	if _, err := b.statWithClient(client, key); err != nil {
		if errors.Is(err, ErrNotFound) {
			return ErrNotFound
		}
		return err
	}

	if err := client.Delete(key); err != nil {
		if isFTPNotFound(err) {
			return ErrNotFound
		}
		return b.wrapFTPError("delete", key, err)
	}
	return nil
}

func (b *FTPBackend) pruneEmptyParentDirs(client ftpClient, key string) error {
	if client == nil {
		return nil
	}
	for _, dir := range remoteParentDirsBelowBoundary(key, b.basePath) {
		if err := client.RemoveDir(dir); err != nil {
			if isFTPNotFound(err) || isFTPDirectoryNotEmpty(err) {
				return nil
			}
			return b.wrapFTPError("rmdir", dir, err)
		}
	}
	return nil
}

func (b *FTPBackend) statWithClient(client ftpClient, key string) (ObjectStat, error) {
	size, err := client.FileSize(key)
	if err != nil {
		if isFTPNotFound(err) {
			return ObjectStat{}, ErrNotFound
		}
		return ObjectStat{}, b.wrapFTPError("stat", key, err)
	}

	modTime := time.Time{}
	modErr := error(nil)
	if withTime, ok := client.(interface {
		GetTime(path string) (time.Time, error)
	}); ok {
		modTime, modErr = withTime.GetTime(key)
		if modErr != nil && isFTPNotFound(modErr) {
			return ObjectStat{}, ErrNotFound
		}
	}
	if modErr != nil && !isFTPTimeUnsupported(modErr) {
		return ObjectStat{}, b.wrapFTPError("stat", key, modErr)
	}

	return ObjectStat{
		BackendName: b.name,
		ObjectKey:   key,
		Size:        size,
		ModTime:     modTime,
	}, nil
}

func (b *FTPBackend) wrapFTPError(op string, key string, err error) error {
	classified := WrapRetryable(err, isRetryableFTPError(err))
	if key == "" {
		return fmt.Errorf("ftp backend %q %s failed: %w", b.name, op, classified)
	}
	return fmt.Errorf("ftp backend %q %s %q failed: %w", b.name, op, key, classified)
}

func isFTPNotFound(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, os.ErrNotExist) {
		return true
	}
	var textErr *textproto.Error
	if errors.As(err, &textErr) {
		if textErr.Code == 550 {
			msg := strings.ToLower(strings.TrimSpace(textErr.Msg))
			if strings.Contains(msg, "not found") ||
				strings.Contains(msg, "no such file") ||
				strings.Contains(msg, "cannot find") ||
				strings.Contains(msg, "could not get file size") ||
				strings.Contains(msg, "failed to open file") ||
				strings.Contains(msg, "not a plain file") {
				return true
			}
		}
	}
	msg := strings.ToLower(strings.TrimSpace(err.Error()))
	return strings.Contains(msg, "not found") ||
		strings.Contains(msg, "no such file") ||
		strings.Contains(msg, "could not get file size") ||
		strings.Contains(msg, "failed to open file") ||
		strings.Contains(msg, "does not exist")
}

func isFTPDirectoryExists(err error) bool {
	if err == nil {
		return false
	}
	var textErr *textproto.Error
	if errors.As(err, &textErr) {
		if textErr.Code == 550 || textErr.Code == 521 {
			msg := strings.ToLower(strings.TrimSpace(textErr.Msg))
			return strings.Contains(msg, "exist") ||
				strings.Contains(msg, "create directory operation failed")
		}
	}
	msg := strings.ToLower(strings.TrimSpace(err.Error()))
	return strings.Contains(msg, "exist") ||
		strings.Contains(msg, "create directory operation failed")
}

func isFTPDirectoryNotEmpty(err error) bool {
	if err == nil {
		return false
	}
	var textErr *textproto.Error
	if errors.As(err, &textErr) {
		msg := strings.ToLower(strings.TrimSpace(textErr.Msg))
		return strings.Contains(msg, "not empty")
	}
	msg := strings.ToLower(strings.TrimSpace(err.Error()))
	return strings.Contains(msg, "not empty")
}

func isFTPTimeUnsupported(err error) bool {
	if err == nil {
		return false
	}
	var textErr *textproto.Error
	if errors.As(err, &textErr) {
		return textErr.Code == 500 || textErr.Code == 501 || textErr.Code == 502 || textErr.Code == 504
	}
	msg := strings.ToLower(strings.TrimSpace(err.Error()))
	return strings.Contains(msg, "command not implemented") ||
		strings.Contains(msg, "mdtm not") ||
		strings.Contains(msg, "unknown command")
}

func isRetryableFTPError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, io.ErrUnexpectedEOF) {
		return true
	}
	var netErr net.Error
	if errors.As(err, &netErr) && (netErr.Timeout() || netErr.Temporary()) {
		return true
	}

	var textErr *textproto.Error
	if errors.As(err, &textErr) {
		switch textErr.Code {
		case 421, 425, 426, 450, 451, 452:
			return true
		case 530, 532, 550, 553:
			return false
		}
	}

	msg := strings.ToLower(strings.TrimSpace(err.Error()))
	if strings.Contains(msg, "timeout") ||
		strings.Contains(msg, "connection reset") ||
		strings.Contains(msg, "connection lost") ||
		strings.Contains(msg, "broken pipe") ||
		strings.Contains(msg, "connection refused") ||
		strings.Contains(msg, "connection aborted") ||
		strings.Contains(msg, "temporarily unavailable") {
		return true
	}
	return false
}

func shouldVerifyFTPPutAfterFailure(err error) bool {
	if err == nil {
		return false
	}
	var textErr *textproto.Error
	if errors.As(err, &textErr) {
		switch textErr.Code {
		case 530, 550, 553:
			return false
		}
	}
	return isRetryableFTPError(err)
}
