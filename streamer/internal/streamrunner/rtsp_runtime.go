package streamrunner

import "github.com/bluenviron/gortsplib/v5"

// StreamUID exposes the current stream identifier for logging.
func (r *StreamRunner) StreamUID() string {
	if r == nil || r.SC == nil {
		return ""
	}
	return r.SC.StreamUID
}

// PrimaryStream returns the primary RTSP server stream.
func (r *StreamRunner) PrimaryStream() *gortsplib.ServerStream {
	if r == nil {
		return nil
	}
	return r.GStream
}

// TranscodeStream returns the RTSP server stream for transcoded output.
func (r *StreamRunner) TranscodeStream() *gortsplib.ServerStream {
	if r == nil {
		return nil
	}
	return r.GStreamTranscode
}

// SwapPrimaryStream replaces the primary RTSP stream pointer and returns the previous stream.
func (r *StreamRunner) SwapPrimaryStream(next *gortsplib.ServerStream) *gortsplib.ServerStream {
	if r == nil {
		return nil
	}
	r.GStreamMu.Lock()
	prev := r.GStream
	r.GStream = next
	r.GStreamMu.Unlock()
	return prev
}

// SwapTranscodeStream replaces the transcode RTSP stream pointer and returns the previous stream.
func (r *StreamRunner) SwapTranscodeStream(next *gortsplib.ServerStream) *gortsplib.ServerStream {
	if r == nil {
		return nil
	}
	r.GStreamTranscodeMu.Lock()
	prev := r.GStreamTranscode
	r.GStreamTranscode = next
	r.GStreamTranscodeMu.Unlock()
	return prev
}

// LockPrimaryStream guards access to the primary RTSP stream.
func (r *StreamRunner) LockPrimaryStream() {
	if r == nil {
		return
	}
	r.GStreamMu.Lock()
}

// UnlockPrimaryStream releases the primary RTSP stream lock.
func (r *StreamRunner) UnlockPrimaryStream() {
	if r == nil {
		return
	}
	r.GStreamMu.Unlock()
}

// LockTranscodeStream guards access to the transcoded RTSP stream.
func (r *StreamRunner) LockTranscodeStream() {
	if r == nil {
		return
	}
	r.GStreamTranscodeMu.Lock()
}

// UnlockTranscodeStream releases the transcoded RTSP stream lock.
func (r *StreamRunner) UnlockTranscodeStream() {
	if r == nil {
		return
	}
	r.GStreamTranscodeMu.Unlock()
}
