package streamrunner

// CountTranscodeWorkers aggregates transcode worker stats across handlers.
func CountTranscodeWorkers(handlers []StreamHandler) (workers int, queueUsed int, queueCap int) {
	for _, h := range handlers {
		switch hh := h.(type) {
		case *TranscodeHandler:
			w, u, c := hh.workerStats()
			workers += w
			queueUsed += u
			queueCap += c
		case *CompositeHandler:
			w, u, c := CountTranscodeWorkers(hh.handlers)
			workers += w
			queueUsed += u
			queueCap += c
		}
	}
	return workers, queueUsed, queueCap
}

// CountTranscodeStopTimeouts aggregates transcode worker stop timeouts across handlers.
func CountTranscodeStopTimeouts(handlers []StreamHandler) int64 {
	type stopTimeoutReporter interface {
		stopTimeouts() int64
	}

	var total int64
	for _, h := range handlers {
		if reporter, ok := h.(stopTimeoutReporter); ok {
			total += reporter.stopTimeouts()
			continue
		}
		switch hh := h.(type) {
		case *CompositeHandler:
			total += CountTranscodeStopTimeouts(hh.handlers)
		}
	}
	return total
}
