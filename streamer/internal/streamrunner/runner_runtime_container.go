package streamrunner

import (
	"videostream/internal/streamio"

	"github.com/asticode/go-astiav"
)

type runnerRuntimeContainer struct {
	defaultRTSPTransportForInput func(inputURL string) string
	openInputWithFallback        func(inputURL string, preferredTransport string) (*astiav.FormatContext, string, streamio.InputOpenStats, error)
	registerFormatContext        func(fc *astiav.FormatContext, streamUID string)
	registerFormatContextRunner  func(fc *astiav.FormatContext, runner *StreamRunner)
	closeInput                   func(fc *astiav.FormatContext)
}

func defaultRunnerRuntimeContainer() runnerRuntimeContainer {
	return runnerRuntimeContainer{
		defaultRTSPTransportForInput: streamio.DefaultRTSPTransportForInput,
		openInputWithFallback:        streamio.OpenInputWithFallback,
		registerFormatContext:        registerFFmpegFormatContext,
		registerFormatContextRunner:  registerFFmpegFormatContextRunner,
		closeInput:                   closeFFmpegInput,
	}
}

func (r *StreamRunner) runtimeContainer() runnerRuntimeContainer {
	if r == nil {
		return defaultRunnerRuntimeContainer()
	}
	if r.runtime.defaultRTSPTransportForInput == nil ||
		r.runtime.openInputWithFallback == nil ||
		r.runtime.registerFormatContext == nil ||
		r.runtime.registerFormatContextRunner == nil ||
		r.runtime.closeInput == nil {
		return defaultRunnerRuntimeContainer()
	}
	return r.runtime
}
