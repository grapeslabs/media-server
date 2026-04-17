package archivestorage

import (
	"bytes"
	"crypto/rand"
	"crypto/rsa"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"videostream/internal/config"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

const (
	integrationSFTPUsername = "integration-sftp-user"
	integrationSFTPPassword = "integration-sftp-pass"
)

func TestSFTPBackendIntegrationReadWriteDelete(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("linux-authoritative integration test")
	}
	if testing.Short() {
		t.Skip("integration test skipped with -short")
	}

	_, streamCfg, backendCfg, stopServer := loadIntegrationSFTPConfig(t)
	backend, err := NewSFTPBackendFromConfig(backendCfg)
	if err != nil {
		t.Fatalf("NewSFTPBackendFromConfig() failed: %v", err)
	}

	testPrefix := fmt.Sprintf("integration/archivestorage/sftp/%d", time.Now().UnixNano())
	relPath := testPrefix + "/segment.ts"
	ref := ObjectRef{
		BackendName:  backend.Name(),
		ObjectKey:    relPath,
		RelativePath: relPath,
	}

	payload := []byte("integration-sftp-payload")
	meta := PutMeta{ContentType: "video/MP2T"}

	t.Cleanup(func() {
		_ = backend.Delete(streamCfg, ref)
		stopServer()
	})

	putStat, err := backend.Put(streamCfg, ref, bytes.NewReader(payload), meta)
	if err != nil {
		t.Fatalf("Put() failed for backend %q on host %q: %v", backend.Name(), backendCfg.Host, err)
	}
	if putStat.Size != int64(len(payload)) {
		t.Fatalf("Put() size = %d, want %d", putStat.Size, len(payload))
	}

	stat, err := backend.Stat(streamCfg, ref)
	if err != nil {
		t.Fatalf("Stat() failed after Put: %v", err)
	}
	if stat.Size != int64(len(payload)) {
		t.Fatalf("Stat() size = %d, want %d", stat.Size, len(payload))
	}

	obj, err := backend.Open(streamCfg, ref)
	if err != nil {
		t.Fatalf("Open() failed after Put: %v", err)
	}
	if obj == nil {
		t.Fatal("Open() returned nil object")
	}
	readPayload, err := io.ReadAll(obj.Reader)
	_ = obj.Reader.Close()
	if err != nil {
		t.Fatalf("Open() reader read failed: %v", err)
	}
	if !bytes.Equal(readPayload, payload) {
		t.Fatalf("Open() payload mismatch: got=%q want=%q", string(readPayload), string(payload))
	}

	if err := backend.Delete(streamCfg, ref); err != nil {
		t.Fatalf("Delete() failed: %v", err)
	}

	if _, err := backend.Stat(streamCfg, ref); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Stat() after delete error = %v, want ErrNotFound", err)
	}
	if _, err := backend.Open(streamCfg, ref); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Open() after delete error = %v, want ErrNotFound", err)
	}
}

func loadIntegrationSFTPConfig(t *testing.T) (*config.Config, *config.StreamConfig, config.StorageBackendConfig, func()) {
	t.Helper()

	candidates := make([]string, 0, 3)
	if envPath := strings.TrimSpace(os.Getenv("MEDIA_SERVER_CONFIG")); envPath != "" {
		candidates = append(candidates, envPath)
	}
	candidates = append(candidates, "config.toml", "../../config.toml")

	var configPath string
	for _, candidate := range candidates {
		if _, err := os.Stat(candidate); err == nil {
			configPath = candidate
			break
		}
	}
	if configPath == "" {
		return loadFallbackIntegrationSFTPConfig(t, fmt.Sprintf("integration config not found (checked: %s)", strings.Join(candidates, ", ")))
	}

	cfg, err := config.Load(configPath)
	if err != nil {
		return loadFallbackIntegrationSFTPConfig(t, fmt.Sprintf("config.Load(%q) failed: %v", configPath, err))
	}

	streamCfg, backendCfg, skipReason := pickIntegrationSFTPBackend(cfg)
	if skipReason != "" {
		return loadFallbackIntegrationSFTPConfig(t, fmt.Sprintf("sftp integration fallback for %q: %s", configPath, skipReason))
	}

	return cfg, streamCfg, backendCfg, func() {}
}

func loadFallbackIntegrationSFTPConfig(t *testing.T, reason string) (*config.Config, *config.StreamConfig, config.StorageBackendConfig, func()) {
	t.Helper()
	t.Logf("%s; using in-process SFTP server fallback", reason)

	rootDir := t.TempDir()
	listener, stopServer, err := startIntegrationSFTPServer(rootDir)
	if err != nil {
		t.Fatalf("startIntegrationSFTPServer() failed: %v", err)
	}

	host, portText, err := net.SplitHostPort(listener.Addr().String())
	if err != nil {
		stopServer()
		t.Fatalf("SplitHostPort(%q) failed: %v", listener.Addr().String(), err)
	}
	port, err := strconv.Atoi(portText)
	if err != nil {
		stopServer()
		t.Fatalf("Atoi(%q) failed: %v", portText, err)
	}

	backendCfg := config.StorageBackendConfig{
		Name:     "integration-sftp-fallback",
		Type:     "sftp",
		Host:     host,
		Port:     port,
		Username: integrationSFTPUsername,
		Password: integrationSFTPPassword,
		BasePath: "integration-fallback",
	}

	return nil, nil, backendCfg, stopServer
}

func startIntegrationSFTPServer(rootDir string) (net.Listener, func(), error) {
	hostKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return nil, nil, fmt.Errorf("generate host key: %w", err)
	}
	hostSigner, err := ssh.NewSignerFromKey(hostKey)
	if err != nil {
		return nil, nil, fmt.Errorf("create host signer: %w", err)
	}

	serverConfig := &ssh.ServerConfig{
		PasswordCallback: func(conn ssh.ConnMetadata, pass []byte) (*ssh.Permissions, error) {
			if conn.User() == integrationSFTPUsername && string(pass) == integrationSFTPPassword {
				return nil, nil
			}
			return nil, fmt.Errorf("password rejected for %q", conn.User())
		},
	}
	serverConfig.AddHostKey(hostSigner)

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, nil, fmt.Errorf("listen: %w", err)
	}

	stop := make(chan struct{})
	var workers sync.WaitGroup
	workers.Add(1)
	go func() {
		defer workers.Done()
		for {
			conn, acceptErr := listener.Accept()
			if acceptErr != nil {
				select {
				case <-stop:
					return
				default:
					return
				}
			}
			workers.Add(1)
			go func(c net.Conn) {
				defer workers.Done()
				serveIntegrationSFTPConn(c, serverConfig, rootDir)
			}(conn)
		}
	}()

	closeFn := func() {
		close(stop)
		_ = listener.Close()
		workers.Wait()
	}
	return listener, closeFn, nil
}

func serveIntegrationSFTPConn(conn net.Conn, cfg *ssh.ServerConfig, rootDir string) {
	defer conn.Close()

	_, chans, reqs, err := ssh.NewServerConn(conn, cfg)
	if err != nil {
		return
	}
	go ssh.DiscardRequests(reqs)

	for newChannel := range chans {
		if newChannel.ChannelType() != "session" {
			_ = newChannel.Reject(ssh.UnknownChannelType, "unknown channel type")
			continue
		}
		channel, requests, err := newChannel.Accept()
		if err != nil {
			continue
		}
		serveIntegrationSFTPSession(channel, requests, rootDir)
	}
}

func serveIntegrationSFTPSession(channel ssh.Channel, requests <-chan *ssh.Request, rootDir string) {
	defer channel.Close()

	for req := range requests {
		if req.Type != "subsystem" || len(req.Payload) < 5 || string(req.Payload[4:]) != "sftp" {
			_ = req.Reply(false, nil)
			continue
		}
		_ = req.Reply(true, nil)

		server, err := sftp.NewServer(
			channel,
			sftp.WithServerWorkingDirectory(rootDir),
		)
		if err != nil {
			return
		}
		if serveErr := server.Serve(); serveErr != nil && !errors.Is(serveErr, io.EOF) {
			_ = server.Close()
			return
		}
		_ = server.Close()
		return
	}
}

func pickIntegrationSFTPBackend(cfg *config.Config) (*config.StreamConfig, config.StorageBackendConfig, string) {
	backendByName := make(map[string]config.StorageBackendConfig, len(cfg.StorageBackends))
	sftpBackends := make([]config.StorageBackendConfig, 0, len(cfg.StorageBackends))
	for _, backendCfg := range cfg.StorageBackends {
		if !strings.EqualFold(strings.TrimSpace(backendCfg.Type), "sftp") {
			continue
		}
		sftpBackends = append(sftpBackends, backendCfg)
		backendByName[strings.TrimSpace(backendCfg.Name)] = backendCfg
	}
	if len(sftpBackends) == 0 {
		return nil, config.StorageBackendConfig{}, "no sftp backend configured"
	}

	reasons := make([]string, 0, len(sftpBackends))
	for i := range cfg.Streams {
		streamCfg := &cfg.Streams[i]
		backendName := strings.TrimSpace(streamCfg.ArchiveOffloadBackend)
		if backendName == "" {
			continue
		}
		backendCfg, ok := backendByName[backendName]
		if !ok {
			continue
		}
		if reason := sftpIntegrationBackendSkipReason(backendCfg); reason != "" {
			streamUID := strings.TrimSpace(streamCfg.StreamUID)
			if streamUID == "" {
				streamUID = "(empty-stream-uid)"
			}
			reasons = append(reasons, fmt.Sprintf("stream %q backend %q: %s", streamUID, backendName, reason))
			continue
		}
		return streamCfg, backendCfg, ""
	}

	for _, backendCfg := range sftpBackends {
		if reason := sftpIntegrationBackendSkipReason(backendCfg); reason != "" {
			reasons = append(reasons, fmt.Sprintf("backend %q: %s", strings.TrimSpace(backendCfg.Name), reason))
			continue
		}
		return nil, backendCfg, ""
	}

	if len(reasons) == 0 {
		return nil, config.StorageBackendConfig{}, "no usable sftp backend configuration found"
	}
	return nil, config.StorageBackendConfig{}, strings.Join(reasons, "; ")
}

func sftpIntegrationBackendSkipReason(cfg config.StorageBackendConfig) string {
	host := strings.TrimSpace(cfg.Host)
	if host == "" {
		return "missing host"
	}

	username := strings.TrimSpace(cfg.Username)
	if username == "" {
		return "missing username"
	}

	password := strings.TrimSpace(cfg.Password)
	keyPath := strings.TrimSpace(cfg.KeyPath)
	if password == "" && keyPath == "" {
		return "missing authentication: configure password or key_path"
	}

	if keyPath != "" {
		if _, err := os.Stat(keyPath); err != nil {
			return fmt.Sprintf("key_path %q is not accessible: %v", keyPath, err)
		}
	}

	return ""
}
