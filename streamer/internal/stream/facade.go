package stream

import (
	"videostream/internal/config"
	"videostream/internal/rtsp"
	"videostream/internal/streamrunner"

	"github.com/bluenviron/gortsplib/v5"
)

const (
	StateRecv         = streamrunner.StateRecv
	StateRunning      = streamrunner.StateRunning
	StateStopping     = streamrunner.StateStopping
	StateReconnecting = streamrunner.StateReconnecting
)

type StreamState = streamrunner.StreamState
type PacketWithGen = streamrunner.PacketWithGen
type StreamRunner = streamrunner.StreamRunner
type StreamHandler = streamrunner.StreamHandler
type CompositeHandler = streamrunner.CompositeHandler
type DefaultHandler = streamrunner.DefaultHandler
type RTSPHandler = streamrunner.RTSPHandler
type TranscodeHandler = streamrunner.TranscodeHandler

func NewStreamRunner(sc *config.StreamConfig, server *gortsplib.Server, handler *rtsp.ServerHandler, done chan struct{}) (*StreamRunner, error) {
	return streamrunner.NewStreamRunner(sc, server, handler, done)
}

func NewTranscodeHandlerForRunner(sc *config.StreamConfig, next []StreamHandler) (*TranscodeHandler, error) {
	return streamrunner.NewTranscodeHandlerForRunner(sc, next)
}

func NewCompositeHandler(h []StreamHandler) *CompositeHandler {
	return streamrunner.NewCompositeHandler(h)
}
