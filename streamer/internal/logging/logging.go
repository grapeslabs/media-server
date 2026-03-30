package logging

import (
	"fmt"
	"log"
	"os"
	"strings"
	"sync/atomic"
)

// Level controls minimal severity that should be emitted.
type Level int32

const (
	LevelDebug Level = iota
	LevelInfo
	LevelWarn
	LevelError
	LevelCritical
)

var currentLevel atomic.Int32

func init() {
	currentLevel.Store(int32(LevelInfo))
}

func (l Level) String() string {
	switch l {
	case LevelDebug:
		return "debug"
	case LevelInfo:
		return "info"
	case LevelWarn:
		return "warn"
	case LevelError:
		return "error"
	case LevelCritical:
		return "critical"
	default:
		return "unknown"
	}
}

// ParseLevel parses textual level and returns normalized Level.
func ParseLevel(raw string) (Level, error) {
	s := strings.ToLower(strings.TrimSpace(raw))
	switch s {
	case "debug":
		return LevelDebug, nil
	case "", "info":
		return LevelInfo, nil
	case "warn", "warning":
		return LevelWarn, nil
	case "error", "err":
		return LevelError, nil
	case "critical", "crit":
		return LevelCritical, nil
	default:
		return LevelInfo, fmt.Errorf("unsupported log level %q (allowed: debug, info, warn, error, critical)", raw)
	}
}

func NormalizedLevelName(raw string) (string, error) {
	lvl, err := ParseLevel(raw)
	if err != nil {
		return "", err
	}
	return lvl.String(), nil
}

func SetLevel(level Level) {
	currentLevel.Store(int32(level))
}

func SetLevelFromString(raw string) error {
	lvl, err := ParseLevel(raw)
	if err != nil {
		return err
	}
	SetLevel(lvl)
	return nil
}

func GetLevel() Level {
	return Level(currentLevel.Load())
}

func Enabled(level Level) bool {
	return level >= GetLevel()
}

func Debug(args ...any) {
	logln(LevelDebug, args...)
}

func Debugf(format string, args ...any) {
	logf(LevelDebug, format, args...)
}

func Info(args ...any) {
	logln(LevelInfo, args...)
}

func Infof(format string, args ...any) {
	logf(LevelInfo, format, args...)
}

func Warn(args ...any) {
	logln(LevelWarn, args...)
}

func Warnf(format string, args ...any) {
	logf(LevelWarn, format, args...)
}

func Error(args ...any) {
	logln(LevelError, args...)
}

func Errorf(format string, args ...any) {
	logf(LevelError, format, args...)
}

func Critical(args ...any) {
	logln(LevelCritical, args...)
}

func Criticalf(format string, args ...any) {
	logf(LevelCritical, format, args...)
}

func Fatal(args ...any) {
	Critical(args...)
	Shutdown()
	os.Exit(1)
}

func Fatalf(format string, args ...any) {
	Criticalf(format, args...)
	Shutdown()
	os.Exit(1)
}

func logln(level Level, args ...any) {
	if !Enabled(level) {
		return
	}
	prefix := "[" + strings.ToUpper(level.String()) + "]"
	out := make([]any, 0, len(args)+1)
	out = append(out, prefix)
	out = append(out, args...)
	log.Println(out...)
	reportToSentry(level, strings.TrimSpace(fmt.Sprintln(args...)))
}

func logf(level Level, format string, args ...any) {
	if !Enabled(level) {
		return
	}
	prefix := "[" + strings.ToUpper(level.String()) + "] "
	log.Printf(prefix+format, args...)
	reportToSentry(level, fmt.Sprintf(format, args...))
}
