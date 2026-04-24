package archivestorage

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path"
	"strconv"
	"strings"
	"time"

	"videostream/internal/config"
	"videostream/internal/logging"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

const (
	defaultSFTPPort        = 22
	defaultSFTPDialTimeout = 15 * time.Second
)

type sftpRemoteFile interface {
	io.Reader
	io.Writer
	io.Closer
	Stat() (os.FileInfo, error)
}

type sftpClient interface {
	Open(name string) (sftpRemoteFile, error)
	OpenFile(name string, flags int) (sftpRemoteFile, error)
	Stat(name string) (os.FileInfo, error)
	Remove(name string) error
	RemoveDirectory(path string) error
	Rename(oldName string, newName string) error
	MkdirAll(path string) error
	Close() error
}

type sftpSessionFactory func() (sftpClient, func(), error)

type sftpPooledSession struct {
	client  sftpClient
	closeFn func()
}

type sftpClientAdapter struct {
	client *sftp.Client
}

func (a *sftpClientAdapter) Open(name string) (sftpRemoteFile, error) {
	return a.client.Open(name)
}

func (a *sftpClientAdapter) OpenFile(name string, flags int) (sftpRemoteFile, error) {
	return a.client.OpenFile(name, flags)
}

func (a *sftpClientAdapter) Stat(name string) (os.FileInfo, error) {
	return a.client.Stat(name)
}

func (a *sftpClientAdapter) Remove(name string) error {
	return a.client.Remove(name)
}

func (a *sftpClientAdapter) RemoveDirectory(path string) error {
	return a.client.RemoveDirectory(path)
}

func (a *sftpClientAdapter) Rename(oldName string, newName string) error {
	return a.client.Rename(oldName, newName)
}

func (a *sftpClientAdapter) MkdirAll(path string) error {
	return a.client.MkdirAll(path)
}

func (a *sftpClientAdapter) Close() error {
	return a.client.Close()
}

type SFTPBackend struct {
	name      string
	host      string
	port      int
	basePath  string
	sshConfig *ssh.ClientConfig

	sessionFactory sftpSessionFactory
	sessionPool    chan sftpPooledSession
}

func NewSFTPBackendFromConfig(cfg config.StorageBackendConfig) (*SFTPBackend, error) {
	return newSFTPBackendFromConfigWithSessionFactory(cfg, nil)
}

func newSFTPBackendFromConfigWithSessionFactory(cfg config.StorageBackendConfig, factory sftpSessionFactory) (*SFTPBackend, error) {
	name := strings.TrimSpace(cfg.Name)
	if name == "" {
		return nil, fmt.Errorf("name is required")
	}
	if strings.ToLower(strings.TrimSpace(cfg.Type)) != "sftp" {
		return nil, fmt.Errorf("backend %q: type must be sftp", name)
	}

	host := strings.TrimSpace(cfg.Host)
	if host == "" {
		return nil, fmt.Errorf("backend %q: host is required for sftp", name)
	}

	username := strings.TrimSpace(cfg.Username)
	if username == "" {
		return nil, fmt.Errorf("backend %q: username is required for sftp", name)
	}

	password := strings.TrimSpace(cfg.Password)
	keyPath := strings.TrimSpace(cfg.KeyPath)
	if password == "" && keyPath == "" {
		return nil, fmt.Errorf("backend %q: password or key_path is required for sftp", name)
	}

	basePath, err := normalizeSFTPBasePath(cfg.BasePath)
	if err != nil {
		return nil, fmt.Errorf("backend %q: invalid base_path: %w", name, err)
	}

	authMethods, err := buildSFTPAuthMethods(password, keyPath)
	if err != nil {
		return nil, fmt.Errorf("backend %q: %w", name, err)
	}
	hostKeyCallback, err := buildSFTPHostKeyCallback(name, cfg)
	if err != nil {
		return nil, fmt.Errorf("backend %q: %w", name, err)
	}

	port := cfg.Port
	if port == 0 {
		port = defaultSFTPPort
	}
	if port <= 0 || port > 65535 {
		return nil, fmt.Errorf("backend %q: port must be in range [1..65535]", name)
	}

	poolSize := cfg.MaxConcurrentUploads
	var sessionPool chan sftpPooledSession
	if poolSize > 0 {
		sessionPool = make(chan sftpPooledSession, poolSize)
	}

	backend := &SFTPBackend{
		name:     name,
		host:     host,
		port:     port,
		basePath: basePath,
		sshConfig: &ssh.ClientConfig{
			User:            username,
			Auth:            authMethods,
			HostKeyCallback: hostKeyCallback,
			Timeout:         defaultSFTPDialTimeout,
		},
		sessionPool: sessionPool,
	}
	if factory != nil {
		backend.sessionFactory = factory
	} else {
		backend.sessionFactory = backend.defaultSessionFactory()
	}

	return backend, nil
}

func buildSFTPAuthMethods(password string, keyPath string) ([]ssh.AuthMethod, error) {
	methods := make([]ssh.AuthMethod, 0, 2)

	if keyPath != "" {
		pemBytes, err := os.ReadFile(keyPath)
		if err != nil {
			return nil, fmt.Errorf("read key_path %q: %w", keyPath, err)
		}
		signer, err := ssh.ParsePrivateKey(pemBytes)
		if err != nil {
			return nil, fmt.Errorf("parse key_path %q: %w", keyPath, err)
		}
		methods = append(methods, ssh.PublicKeys(signer))
	}

	if password != "" {
		methods = append(methods, ssh.Password(password))
	}

	if len(methods) == 0 {
		return nil, fmt.Errorf("password or key_path is required for sftp")
	}

	return methods, nil
}

func buildSFTPHostKeyCallback(backendName string, cfg config.StorageBackendConfig) (ssh.HostKeyCallback, error) {
	knownHostsPath := strings.TrimSpace(cfg.KnownHostsPath)
	if knownHostsPath != "" {
		callback, err := knownhosts.New(knownHostsPath)
		if err != nil {
			return nil, fmt.Errorf("invalid known_hosts_path %q: %w", knownHostsPath, err)
		}
		return callback, nil
	}

	pinnedFingerprint := strings.TrimSpace(cfg.HostKeySHA256)
	if pinnedFingerprint != "" {
		return func(_ string, _ net.Addr, key ssh.PublicKey) error {
			got := ssh.FingerprintSHA256(key)
			if got != pinnedFingerprint {
				return fmt.Errorf("host key fingerprint mismatch: got %q, expected %q", got, pinnedFingerprint)
			}
			return nil
		}, nil
	}

	logging.Warnf("sftp backend %q: host key verification is disabled; set known_hosts_path or host_key_sha256", backendName)
	return ssh.InsecureIgnoreHostKey(), nil
}

func normalizeSFTPBasePath(raw string) (string, error) {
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

func (b *SFTPBackend) defaultSessionFactory() sftpSessionFactory {
	return func() (sftpClient, func(), error) {
		address := net.JoinHostPort(strings.TrimSpace(b.host), strconv.Itoa(b.port))
		sshClient, err := ssh.Dial("tcp", address, b.sshConfig)
		if err != nil {
			return nil, nil, err
		}

		client, err := sftp.NewClient(sshClient)
		if err != nil {
			_ = sshClient.Close()
			return nil, nil, err
		}

		closeFn := func() {
			_ = client.Close()
			_ = sshClient.Close()
		}
		return &sftpClientAdapter{client: client}, closeFn, nil
	}
}

func (b *SFTPBackend) Name() string {
	return b.name
}

func (b *SFTPBackend) normalizeObjectKey(ref ObjectRef) (string, error) {
	return normalizeBackendObjectKey(b.basePath, ref)
}

func (b *SFTPBackend) Open(sc *config.StreamConfig, ref ObjectRef) (*SegmentObject, error) {
	_ = sc

	key, err := b.normalizeObjectKey(ref)
	if err != nil {
		return nil, err
	}

	client, releaseFn, err := b.openSession()
	if err != nil {
		return nil, b.wrapSFTPError("open", key, err)
	}
	reuseSession := true
	defer func() {
		releaseFn(reuseSession)
	}()

	file, err := client.Open(key)
	if err != nil {
		if isSFTPNotFound(err) {
			return nil, ErrNotFound
		}
		wrapped := b.wrapSFTPError("open", key, err)
		reuseSession = !IsRetryable(wrapped)
		return nil, wrapped
	}
	defer file.Close()

	info, err := file.Stat()
	if err != nil {
		if isSFTPNotFound(err) {
			return nil, ErrNotFound
		}
		wrapped := b.wrapSFTPError("open", key, err)
		reuseSession = !IsRetryable(wrapped)
		return nil, wrapped
	}

	if err := validateRemotePayloadSize(info.Size()); err != nil {
		return nil, b.wrapSFTPError("open", key, err)
	}

	payload, err := readRemotePayloadBounded(file)
	if err != nil {
		wrapped := b.wrapSFTPError("open", key, err)
		reuseSession = !IsRetryable(wrapped)
		return nil, wrapped
	}

	size := info.Size()
	if size <= 0 {
		size = int64(len(payload))
	}
	return &SegmentObject{
		Name:    path.Base(key),
		Size:    size,
		ModTime: info.ModTime(),
		Reader: &readSeekCloser{
			Reader: bytes.NewReader(payload),
		},
	}, nil
}

func (b *SFTPBackend) Put(sc *config.StreamConfig, ref ObjectRef, r io.Reader, meta PutMeta) (ObjectStat, error) {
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
		return ObjectStat{}, b.wrapSFTPError("put", key, err)
	}
	reuseSession := true
	defer func() {
		releaseFn(reuseSession)
	}()

	parentDir := path.Dir(key)
	if parentDir != "" && parentDir != "." {
		if err := client.MkdirAll(parentDir); err != nil {
			wrapped := b.wrapSFTPError("put", key, err)
			reuseSession = !IsRetryable(wrapped)
			return ObjectStat{}, wrapped
		}
	}

	tempKey := b.tempObjectKey(key)
	tempFile, err := client.OpenFile(tempKey, os.O_WRONLY|os.O_CREATE|os.O_TRUNC)
	if err != nil {
		wrapped := b.wrapSFTPError("put", key, err)
		reuseSession = !IsRetryable(wrapped)
		return ObjectStat{}, wrapped
	}

	expectedSize, hasExpectedSize := detectReaderSize(r)
	copiedBytes, copyErr := io.Copy(tempFile, r)
	closeErr := tempFile.Close()
	writeErr := copyErr
	if writeErr == nil {
		writeErr = closeErr
	}
	if writeErr != nil {
		b.cleanupTempObject(client, tempKey)
		if hasExpectedSize && shouldVerifySFTPPutAfterFailure(writeErr) {
			if stat, ok := b.recoverPutAfterFailure(client, key, expectedSize, strings.TrimSpace(meta.ContentType)); ok {
				return stat, nil
			}
		}
		wrapped := b.wrapSFTPError("put", key, writeErr)
		reuseSession = !IsRetryable(wrapped)
		return ObjectStat{}, wrapped
	}

	if err := client.Rename(tempKey, key); err != nil {
		b.cleanupTempObject(client, tempKey)
		expectedSizeAfterRename := copiedBytes
		if expectedSizeAfterRename <= 0 && hasExpectedSize {
			expectedSizeAfterRename = expectedSize
		}
		if expectedSizeAfterRename > 0 && shouldVerifySFTPPutAfterFailure(err) {
			if stat, ok := b.recoverPutAfterFailure(client, key, expectedSizeAfterRename, strings.TrimSpace(meta.ContentType)); ok {
				return stat, nil
			}
		}
		wrapped := b.wrapSFTPError("put", key, err)
		reuseSession = !IsRetryable(wrapped)
		return ObjectStat{}, wrapped
	}

	stat, err := b.statWithClient(client, key)
	if err != nil {
		return ObjectStat{
			BackendName: b.name,
			ObjectKey:   key,
			Size:        copiedBytes,
			ContentType: strings.TrimSpace(meta.ContentType),
		}, nil
	}
	if stat.ContentType == "" {
		stat.ContentType = strings.TrimSpace(meta.ContentType)
	}
	return stat, nil
}

func (b *SFTPBackend) Stat(sc *config.StreamConfig, ref ObjectRef) (ObjectStat, error) {
	_ = sc

	key, err := b.normalizeObjectKey(ref)
	if err != nil {
		return ObjectStat{}, err
	}

	client, releaseFn, err := b.openSession()
	if err != nil {
		return ObjectStat{}, b.wrapSFTPError("stat", key, err)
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

func (b *SFTPBackend) Delete(sc *config.StreamConfig, ref ObjectRef) error {
	_ = sc

	key, err := b.normalizeObjectKey(ref)
	if err != nil {
		return err
	}

	client, releaseFn, err := b.openSession()
	if err != nil {
		return b.wrapSFTPError("delete", key, err)
	}
	reuseSession := true
	defer func() {
		releaseFn(reuseSession)
	}()

	if _, err := b.statWithClient(client, key); err != nil {
		if errors.Is(err, ErrNotFound) {
			return ErrNotFound
		}
		reuseSession = !IsRetryable(err)
		return err
	}

	if err := client.Remove(key); err != nil {
		if isSFTPNotFound(err) {
			return ErrNotFound
		}
		wrapped := b.wrapSFTPError("delete", key, err)
		reuseSession = !IsRetryable(wrapped)
		return wrapped
	}
	if pruneErr := b.pruneEmptyParentDirs(client, key); pruneErr != nil && IsRetryable(pruneErr) {
		reuseSession = false
	}
	return nil
}

func (b *SFTPBackend) openSession() (sftpClient, func(bool), error) {
	if b == nil || b.sessionFactory == nil {
		return nil, nil, fmt.Errorf("sftp backend is not initialized")
	}
	if b.sessionPool != nil {
		select {
		case session := <-b.sessionPool:
			if session.client != nil {
				if session.closeFn == nil {
					session.closeFn = func() {}
				}
				return session.client, b.wrapSessionRelease(session.client, session.closeFn), nil
			}
		default:
		}
	}

	client, closeFn, err := b.sessionFactory()
	if err != nil {
		return nil, nil, err
	}
	if closeFn == nil {
		closeFn = func() {}
	}
	return client, b.wrapSessionRelease(client, closeFn), nil
}

func (b *SFTPBackend) wrapSessionRelease(client sftpClient, closeFn func()) func(bool) {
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
		case b.sessionPool <- sftpPooledSession{client: client, closeFn: closeFn}:
		default:
			closeFn()
		}
	}
}

func (b *SFTPBackend) tempObjectKey(finalKey string) string {
	return tempUploadObjectKey(finalKey)
}

func (b *SFTPBackend) cleanupTempObject(client sftpClient, tempKey string) {
	if client == nil {
		return
	}
	if err := client.Remove(tempKey); err != nil && !isSFTPNotFound(err) {
		return
	}
}

func (b *SFTPBackend) recoverPutAfterFailure(client sftpClient, key string, expectedSize int64, contentType string) (ObjectStat, bool) {
	if client == nil || expectedSize < 0 {
		return ObjectStat{}, false
	}
	info, err := client.Stat(key)
	if err != nil {
		return ObjectStat{}, false
	}
	if info.Size() != expectedSize {
		return ObjectStat{}, false
	}
	stat := b.objectStatFromFileInfo(key, info)
	if stat.ContentType == "" {
		stat.ContentType = contentType
	}
	return stat, true
}

func (b *SFTPBackend) pruneEmptyParentDirs(client sftpClient, key string) error {
	if client == nil {
		return nil
	}
	for _, dir := range remoteParentDirsBelowBoundary(key, b.basePath) {
		if err := client.RemoveDirectory(dir); err != nil {
			if isSFTPNotFound(err) || isSFTPDirectoryNotEmpty(err) {
				return nil
			}
			return b.wrapSFTPError("rmdir", dir, err)
		}
	}
	return nil
}

func (b *SFTPBackend) statWithClient(client sftpClient, key string) (ObjectStat, error) {
	info, err := client.Stat(key)
	if err != nil {
		if isSFTPNotFound(err) {
			return ObjectStat{}, ErrNotFound
		}
		return ObjectStat{}, b.wrapSFTPError("stat", key, err)
	}
	return b.objectStatFromFileInfo(key, info), nil
}

func (b *SFTPBackend) objectStatFromFileInfo(key string, info os.FileInfo) ObjectStat {
	return ObjectStat{
		BackendName: b.name,
		ObjectKey:   key,
		Size:        info.Size(),
		ModTime:     info.ModTime(),
	}
}

func (b *SFTPBackend) wrapSFTPError(op string, key string, err error) error {
	classified := WrapRetryable(err, isRetryableSFTPError(err))
	if key == "" {
		return fmt.Errorf("sftp backend %q %s failed: %w", b.name, op, classified)
	}
	return fmt.Errorf("sftp backend %q %s %q failed: %w", b.name, op, key, classified)
}

func isSFTPNotFound(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, os.ErrNotExist) || errors.Is(err, sftp.ErrSSHFxNoSuchFile) {
		return true
	}
	msg := strings.ToLower(strings.TrimSpace(err.Error()))
	return strings.Contains(msg, "no such file")
}

func isSFTPDirectoryNotEmpty(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(strings.TrimSpace(err.Error()))
	return strings.Contains(msg, "not empty")
}

func isRetryableSFTPError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, io.ErrUnexpectedEOF) {
		return true
	}
	var netErr net.Error
	if errors.As(err, &netErr) {
		return netErr.Timeout() || netErr.Temporary()
	}

	if errors.Is(err, sftp.ErrSSHFxNoConnection) ||
		errors.Is(err, sftp.ErrSSHFxConnectionLost) ||
		errors.Is(err, sftp.ErrSSHFxFailure) {
		return true
	}

	if errors.Is(err, sftp.ErrSSHFxPermissionDenied) || errors.Is(err, sftp.ErrSSHFxNoSuchFile) {
		return false
	}

	msg := strings.ToLower(strings.TrimSpace(err.Error()))
	if strings.Contains(msg, "timeout") ||
		strings.Contains(msg, "connection reset") ||
		strings.Contains(msg, "connection lost") ||
		strings.Contains(msg, "broken pipe") ||
		strings.Contains(msg, "connection refused") ||
		strings.Contains(msg, "connection aborted") {
		return true
	}
	return false
}

func shouldVerifySFTPPutAfterFailure(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, sftp.ErrSSHFxPermissionDenied) {
		return false
	}
	return isRetryableSFTPError(err)
}
