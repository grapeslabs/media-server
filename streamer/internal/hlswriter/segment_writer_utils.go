package hlswriter

import (
	"os"
	"time"

	"videostream/internal/logging"
)

func fileWriteFunc(f *os.File) func([]byte) (int, error) {
	return func(p []byte) (int, error) {
		return f.Write(p)
	}
}

func dirExists(path string) bool {
	if path == "" {
		return false
	}
	st, err := os.Stat(path)
	if err != nil {
		return false
	}
	return st.IsDir()
}

func rateLimitedLogForTmp(tmp string, msg string) {
	now := time.Now()
	tmpLastLogMu.Lock()
	defer tmpLastLogMu.Unlock()

	if t, ok := tmpLastLog[tmp]; ok {
		if now.Sub(t) < 5*time.Second {
			return
		}
	}
	tmpLastLog[tmp] = now
	// Keep map bounded in long-running processes with recurring path-specific errors.
	if len(tmpLastLog) > 4096 {
		cutoff := now.Add(-10 * time.Minute)
		for k, v := range tmpLastLog {
			if v.Before(cutoff) {
				delete(tmpLastLog, k)
			}
		}
	}
	logging.Warn(msg)
}
