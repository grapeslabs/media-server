package rtsp

import (
	"strings"
	"sync"
	"time"
	"videostream/internal/logging"

	"github.com/bluenviron/gortsplib/v5"
	"github.com/bluenviron/gortsplib/v5/pkg/base"
)

// manages RTSP streams and handles client connections/sessions.
type ServerHandler struct {
	mu         sync.RWMutex
	Streams    map[string]*gortsplib.ServerStream
	UIDByMount map[string]string
	kickUntil  map[*gortsplib.ServerSession]time.Time
	slowClient map[*gortsplib.ServerSession]slowClientState
}

const sessionKickCooldown = 2 * time.Second

const (
	// Give slow clients time to recover before disconnecting them.
	slowClientDisconnectAfter = 45 * time.Second
	// Consider queue-full events as one burst if gaps are short.
	slowClientResetAfterIdle = 15 * time.Second
	// Emit at most one slow-client warning per interval.
	slowClientWarnInterval = 5 * time.Second
	// Disconnect only if queue-full events are persistent, not sporadic.
	slowClientMinEventsBeforeDisconnect = 64
)

type slowClientState struct {
	FirstSeen time.Time
	LastSeen  time.Time
	LastWarn  time.Time
	Events    int
}

// registers a new RTSP server stream at the specified mount path.
func (h *ServerHandler) AddStream(mount string, stream *gortsplib.ServerStream, streamUID string) {
	mount = normalizeMount(mount)
	streamUID = strings.TrimSpace(streamUID)
	h.mu.Lock()
	if h.Streams == nil {
		h.Streams = make(map[string]*gortsplib.ServerStream)
	}
	if h.UIDByMount == nil {
		h.UIDByMount = make(map[string]string)
	}
	h.Streams[mount] = stream
	h.UIDByMount[mount] = streamUID
	h.mu.Unlock()
	logging.Debugf("RTSP: added stream mount=/%s uid=%s", mount, valueOrDash(streamUID))
}

// unregisters an RTSP server stream by its mount path.
func (h *ServerHandler) RemoveStream(mount string) {
	mount = normalizeMount(mount)
	h.mu.Lock()
	streamUID := ""
	if h.UIDByMount != nil {
		streamUID = h.UIDByMount[mount]
		delete(h.UIDByMount, mount)
	}
	delete(h.Streams, mount)
	h.mu.Unlock()
	logging.Debugf("RTSP: removed stream mount=/%s uid=%s", mount, valueOrDash(streamUID))
}

// RemoveStreamIfMatch unregisters mount only when it still points to provided stream instance.
// This protects against replace races where an old runner cleanup must not remove a newer stream.
func (h *ServerHandler) RemoveStreamIfMatch(mount string, stream *gortsplib.ServerStream) bool {
	mount = normalizeMount(mount)
	h.mu.Lock()
	defer h.mu.Unlock()

	cur := h.Streams[mount]
	if cur == nil {
		return false
	}
	if stream != nil && cur != stream {
		return false
	}

	streamUID := ""
	if h.UIDByMount != nil {
		streamUID = h.UIDByMount[mount]
		delete(h.UIDByMount, mount)
	}
	delete(h.Streams, mount)
	logging.Debugf("RTSP: removed stream mount=/%s uid=%s (owner-match)", mount, valueOrDash(streamUID))
	return true
}

// StreamCount returns number of currently mounted RTSP streams.
func (h *ServerHandler) StreamCount() int {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return len(h.Streams)
}

func (h *ServerHandler) OnConnOpen(ctx *gortsplib.ServerHandlerOnConnOpenCtx) {
	logging.Debugf("RTSP: conn opened remote=%s", connRemoteAddr(ctx.Conn))
}

func (h *ServerHandler) OnConnClose(ctx *gortsplib.ServerHandlerOnConnCloseCtx) {
	logging.Debugf("RTSP: conn closed remote=%s err=%v", connRemoteAddr(ctx.Conn), ctx.Error)
}

func (h *ServerHandler) OnSessionOpen(ctx *gortsplib.ServerHandlerOnSessionOpenCtx) {
	remote := connRemoteAddr(ctx.Conn)
	if ctx.Session != nil && remote != "" {
		ctx.Session.SetUserData(remote)
	}
	path := normalizeMount(sessionPath(ctx.Session))
	logging.Debugf("RTSP: session opened remote=%s path=%s uid=%s",
		valueOrDash(remote),
		pathForLog(path),
		h.streamUIDByMount(path),
	)
}

func (h *ServerHandler) OnSessionClose(ctx *gortsplib.ServerHandlerOnSessionCloseCtx) {
	h.clearSessionKickPending(ctx.Session)
	h.clearSlowClientState(ctx.Session)
	path := normalizeMount(sessionPath(ctx.Session))
	logging.Debugf("RTSP: session closed remote=%s path=%s uid=%s err=%v",
		valueOrDash(sessionRemoteAddr(ctx.Session)),
		pathForLog(path),
		h.streamUIDByMount(path),
		ctx.Error,
	)
}

func (h *ServerHandler) OnStreamWriteError(ctx *gortsplib.ServerHandlerOnStreamWriteErrorCtx) {
	if ctx == nil || ctx.Session == nil || !isQueueFullWriteError(ctx.Error) {
		return
	}
	state, shouldWarn, shouldDisconnect := h.noteSlowClientBackpressure(ctx.Session, time.Now())

	path := normalizeMount(sessionPath(ctx.Session))
	uid := h.streamUIDByMount(path)
	remote := valueOrDash(sessionRemoteAddr(ctx.Session))
	if shouldWarn && !shouldDisconnect {
		logging.Warnf("RTSP: slow client backpressure (uid=%s path=%s remote=%s events=%d age=%.1fs): keeping session, dropping overdue outbound packets",
			uid, pathForLog(path), remote, state.Events, time.Since(state.FirstSeen).Seconds())
		return
	}

	if !shouldDisconnect || !h.markSessionKickPending(ctx.Session) {
		return
	}

	logging.Warnf("RTSP: disconnecting slow client (uid=%s path=%s remote=%s err=%v)",
		uid, pathForLog(path), remote, ctx.Error)

	// Isolate backpressure to a single client session.
	go ctx.Session.Close()
}

// handles DESCRIBE requests from RTSP clients.
func (h *ServerHandler) OnDescribe(ctx *gortsplib.ServerHandlerOnDescribeCtx) (*base.Response, *gortsplib.ServerStream, error) {
	mount := normalizeMount(ctx.Path)
	remote := connRemoteAddr(ctx.Conn)
	h.mu.RLock()
	stream := h.Streams[mount]
	streamUID := ""
	if h.UIDByMount != nil {
		streamUID = h.UIDByMount[mount]
	}
	h.mu.RUnlock()
	if stream == nil {
		logging.Debugf("RTSP: Describe path=%s uid=%s remote=%s - not found",
			pathForLog(mount), valueOrDash(streamUID), valueOrDash(remote))
		return &base.Response{StatusCode: base.StatusNotFound}, nil, nil
	}
	logging.Debugf("RTSP: Describe path=%s uid=%s remote=%s - OK",
		pathForLog(mount), valueOrDash(streamUID), valueOrDash(remote))
	return &base.Response{StatusCode: base.StatusOK}, stream, nil
}

// handles SETUP requests from RTSP clients.
func (h *ServerHandler) OnSetup(ctx *gortsplib.ServerHandlerOnSetupCtx) (*base.Response, *gortsplib.ServerStream, error) {
	mount := normalizeMount(ctx.Path)
	remote := connRemoteAddr(ctx.Conn)
	h.mu.RLock()
	stream := h.Streams[mount]
	streamUID := ""
	if h.UIDByMount != nil {
		streamUID = h.UIDByMount[mount]
	}
	h.mu.RUnlock()
	if stream == nil {
		logging.Debugf("RTSP: Setup path=%s uid=%s remote=%s - not found",
			pathForLog(mount), valueOrDash(streamUID), valueOrDash(remote))
		return &base.Response{StatusCode: base.StatusNotFound}, nil, nil
	}
	logging.Debugf("RTSP: Setup path=%s uid=%s remote=%s - OK",
		pathForLog(mount), valueOrDash(streamUID), valueOrDash(remote))
	return &base.Response{StatusCode: base.StatusOK}, stream, nil
}

func (h *ServerHandler) OnPlay(ctx *gortsplib.ServerHandlerOnPlayCtx) (*base.Response, error) {
	mount := normalizeMount(ctx.Path)
	logging.Debugf("RTSP: PLAY path=%s uid=%s remote=%s",
		pathForLog(mount),
		h.streamUIDByMount(mount),
		valueOrDash(connRemoteAddr(ctx.Conn)),
	)
	return &base.Response{StatusCode: base.StatusOK}, nil
}

func normalizeMount(mount string) string {
	mount = strings.TrimSpace(mount)
	return strings.TrimPrefix(mount, "/")
}

func pathForLog(mount string) string {
	if mount == "" {
		return "/"
	}
	return "/" + mount
}

func valueOrDash(v string) string {
	v = strings.TrimSpace(v)
	if v == "" {
		return "-"
	}
	return v
}

func connRemoteAddr(conn *gortsplib.ServerConn) string {
	if conn == nil {
		return ""
	}
	nc := conn.NetConn()
	if nc == nil || nc.RemoteAddr() == nil {
		return ""
	}
	return nc.RemoteAddr().String()
}

func sessionPath(session *gortsplib.ServerSession) string {
	if session == nil {
		return ""
	}
	return session.Path()
}

func sessionRemoteAddr(session *gortsplib.ServerSession) string {
	if session == nil {
		return ""
	}
	v := session.UserData()
	addr, ok := v.(string)
	if !ok {
		return ""
	}
	return addr
}

func (h *ServerHandler) streamUIDByMount(mount string) string {
	mount = normalizeMount(mount)
	h.mu.RLock()
	defer h.mu.RUnlock()
	streamUID := ""
	if h.UIDByMount != nil {
		streamUID = h.UIDByMount[mount]
	}
	return valueOrDash(streamUID)
}

func isQueueFullWriteError(err error) bool {
	if err == nil {
		return false
	}
	lerr := strings.ToLower(err.Error())
	return strings.Contains(lerr, "write queue is full") || strings.Contains(lerr, "queue is full")
}

func (h *ServerHandler) markSessionKickPending(session *gortsplib.ServerSession) bool {
	if session == nil {
		return false
	}
	now := time.Now()
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.kickUntil == nil {
		h.kickUntil = make(map[*gortsplib.ServerSession]time.Time)
	}
	if until, ok := h.kickUntil[session]; ok && now.Before(until) {
		return false
	}
	h.kickUntil[session] = now.Add(sessionKickCooldown)
	return true
}

func (h *ServerHandler) clearSessionKickPending(session *gortsplib.ServerSession) {
	if session == nil {
		return
	}
	h.mu.Lock()
	if h.kickUntil != nil {
		delete(h.kickUntil, session)
	}
	h.mu.Unlock()
}

func (h *ServerHandler) noteSlowClientBackpressure(session *gortsplib.ServerSession, now time.Time) (slowClientState, bool, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()

	if h.slowClient == nil {
		h.slowClient = make(map[*gortsplib.ServerSession]slowClientState)
	}

	state := h.slowClient[session]
	if state.LastSeen.IsZero() || now.Sub(state.LastSeen) > slowClientResetAfterIdle {
		state = slowClientState{FirstSeen: now}
	}
	if state.FirstSeen.IsZero() {
		state.FirstSeen = now
	}

	state.LastSeen = now
	state.Events++

	shouldWarn := state.LastWarn.IsZero() || now.Sub(state.LastWarn) >= slowClientWarnInterval
	if shouldWarn {
		state.LastWarn = now
	}

	age := now.Sub(state.FirstSeen)
	shouldDisconnect := age >= slowClientDisconnectAfter && state.Events >= slowClientMinEventsBeforeDisconnect

	h.slowClient[session] = state
	return state, shouldWarn, shouldDisconnect
}

func (h *ServerHandler) clearSlowClientState(session *gortsplib.ServerSession) {
	if session == nil {
		return
	}
	h.mu.Lock()
	if h.slowClient != nil {
		delete(h.slowClient, session)
	}
	h.mu.Unlock()
}
