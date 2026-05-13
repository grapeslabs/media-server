package streamrunner

import (
	"time"

	"videostream/internal/config"
	runnerhls "videostream/internal/streamrunner/hls"
)

func outputProgressThreshold(sc *config.StreamConfig) time.Duration {
	return runnerhls.OutputProgressThreshold(sc)
}
