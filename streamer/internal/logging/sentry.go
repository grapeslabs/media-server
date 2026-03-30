package logging

import (
	"fmt"
	"reflect"
	"strings"
	"sync/atomic"
	"time"

	"github.com/getsentry/sentry-go"
)

const defaultSentryFlushTimeout = 2 * time.Second

type sentryState struct {
	enabled  bool
	minLevel Level
}

type SentryOptions struct {
	DSN         string
	Environment string
	Release     string
	ServerName  string
	MinLevel    string
	EnableTracing      bool
	TracesSampleRate   float64
	ProfilesSampleRate float64
}

var sentryCfg atomic.Value

func init() {
	sentryCfg.Store(sentryState{
		enabled:  false,
		minLevel: LevelError,
	})
}

func InitSentry(opts SentryOptions) error {
	dsn := strings.TrimSpace(opts.DSN)
	if dsn == "" {
		sentryCfg.Store(sentryState{
			enabled:  false,
			minLevel: LevelError,
		})
		return nil
	}

	minLevelRaw := strings.TrimSpace(opts.MinLevel)
	if minLevelRaw == "" {
		minLevelRaw = LevelError.String()
	}
	minLevel, err := ParseLevel(minLevelRaw)
	if err != nil {
		return fmt.Errorf("invalid sentry_min_level %q: %w", opts.MinLevel, err)
	}

	clientOpts := sentry.ClientOptions{
		Dsn:              dsn,
		Environment:      strings.TrimSpace(opts.Environment),
		Release:          strings.TrimSpace(opts.Release),
		ServerName:       strings.TrimSpace(opts.ServerName),
		AttachStacktrace: true,
		EnableTracing:    shouldEnableTracing(opts.EnableTracing, opts.TracesSampleRate, opts.ProfilesSampleRate),
		TracesSampleRate: normalizeTracesSampleRate(opts.EnableTracing, opts.TracesSampleRate, opts.ProfilesSampleRate),
	}
	setProfilesSampleRateIfSupported(&clientOpts, opts.ProfilesSampleRate)

	if err := sentry.Init(clientOpts); err != nil {
		return fmt.Errorf("failed to init sentry: %w", err)
	}

	sentryCfg.Store(sentryState{
		enabled:  true,
		minLevel: minLevel,
	})

	return nil
}

func Shutdown() {
	st := currentSentryState()
	if !st.enabled {
		return
	}
	sentry.Flush(defaultSentryFlushTimeout)
}

func reportToSentry(level Level, message string) {
	st := currentSentryState()
	if !st.enabled || strings.TrimSpace(message) == "" {
		return
	}

	sentryLevel := toSentryLevel(level)
	if level < st.minLevel {
		return
	}

	sentry.WithScope(func(scope *sentry.Scope) {
		scope.SetLevel(sentryLevel)
		scope.SetTag("logger", "videostream")
		sentry.CaptureMessage(message)
	})

	if level >= LevelCritical {
		sentry.Flush(defaultSentryFlushTimeout)
	}
}

func currentSentryState() sentryState {
	v := sentryCfg.Load()
	if v == nil {
		return sentryState{enabled: false, minLevel: LevelError}
	}
	st, ok := v.(sentryState)
	if !ok {
		return sentryState{enabled: false, minLevel: LevelError}
	}
	return st
}

func toSentryLevel(level Level) sentry.Level {
	switch level {
	case LevelDebug:
		return sentry.LevelDebug
	case LevelInfo:
		return sentry.LevelInfo
	case LevelWarn:
		return sentry.LevelWarning
	case LevelError:
		return sentry.LevelError
	case LevelCritical:
		return sentry.LevelFatal
	default:
		return sentry.LevelInfo
	}
}

func shouldEnableTracing(enableTracing bool, tracesRate, profilesRate float64) bool {
	return enableTracing || tracesRate > 0 || profilesRate > 0
}

func normalizeTracesSampleRate(enableTracing bool, tracesRate, profilesRate float64) float64 {
	if tracesRate > 0 {
		return tracesRate
	}
	if enableTracing || profilesRate > 0 {
		return 1.0
	}
	return 0
}

func setProfilesSampleRateIfSupported(clientOpts *sentry.ClientOptions, rate float64) {
	if clientOpts == nil || rate <= 0 {
		return
	}
	v := reflect.ValueOf(clientOpts).Elem()
	f := v.FieldByName("ProfilesSampleRate")
	if f.IsValid() && f.CanSet() && f.Kind() == reflect.Float64 {
		f.SetFloat(rate)
	}
}
