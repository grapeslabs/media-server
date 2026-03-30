package stream

import (
	"testing"
	"time"
	"videostream/internal/config"
)

func TestShouldForceWatchdogReconnect(t *testing.T) {
	now := time.Now()
	threshold := 45 * time.Second

	tests := []struct {
		name               string
		lastSuccessLock    time.Time
		lastWriterProgress time.Time
		state              int32
		reconnectRequested bool
		want               bool
	}{
		{
			name:               "force when lock stale and no progress",
			lastSuccessLock:    now.Add(-60 * time.Second),
			lastWriterProgress: time.Time{},
			state:              StateRunning,
			reconnectRequested: false,
			want:               true,
		},
		{
			name:               "do not force when state is reconnecting",
			lastSuccessLock:    now.Add(-60 * time.Second),
			lastWriterProgress: time.Time{},
			state:              StateReconnecting,
			reconnectRequested: false,
			want:               false,
		},
		{
			name:               "do not force when reconnect already requested",
			lastSuccessLock:    now.Add(-60 * time.Second),
			lastWriterProgress: time.Time{},
			state:              StateRunning,
			reconnectRequested: true,
			want:               false,
		},
		{
			name:               "do not force when lock still within threshold",
			lastSuccessLock:    now.Add(-20 * time.Second),
			lastWriterProgress: time.Time{},
			state:              StateRunning,
			reconnectRequested: false,
			want:               false,
		},
		{
			name:               "do not force when writer has recent progress",
			lastSuccessLock:    now.Add(-60 * time.Second),
			lastWriterProgress: now.Add(-10 * time.Second),
			state:              StateRunning,
			reconnectRequested: false,
			want:               false,
		},
	}

	for _, testCase := range tests {
		t.Run(testCase.name, func(t *testing.T) {
			got := shouldForceWatchdogReconnect(
				now,
				testCase.lastSuccessLock,
				testCase.lastWriterProgress,
				testCase.state,
				testCase.reconnectRequested,
				threshold,
			)
			if got != testCase.want {
				t.Fatalf("shouldForceWatchdogReconnect() = %v, want %v", got, testCase.want)
			}
		})
	}
}

func TestOutputProgressThreshold(t *testing.T) {
	tests := []struct {
		name string
		sc   *config.StreamConfig
		want time.Duration
	}{
		{
			name: "default floor",
			sc:   &config.StreamConfig{},
			want: 30 * time.Second,
		},
		{
			name: "scaled by segment duration",
			sc: &config.StreamConfig{
				SegmentDuration: 15,
			},
			want: 45 * time.Second,
		},
		{
			name: "capped at two minutes",
			sc: &config.StreamConfig{
				SegmentDuration: 120,
			},
			want: 2 * time.Minute,
		},
	}

	for _, testCase := range tests {
		t.Run(testCase.name, func(t *testing.T) {
			got := outputProgressThreshold(testCase.sc)
			if got != testCase.want {
				t.Fatalf("outputProgressThreshold() = %v, want %v", got, testCase.want)
			}
		})
	}
}

func TestShouldForceNoOutputReconnect(t *testing.T) {
	now := time.Now()
	threshold := 30 * time.Second

	tests := []struct {
		name               string
		lastOutputProgress time.Time
		state              int32
		reconnectRequested bool
		want               bool
	}{
		{
			name:               "force when output progress stale",
			lastOutputProgress: now.Add(-40 * time.Second),
			state:              StateRunning,
			reconnectRequested: false,
			want:               true,
		},
		{
			name:               "no force when progress is recent",
			lastOutputProgress: now.Add(-10 * time.Second),
			state:              StateRunning,
			reconnectRequested: false,
			want:               false,
		},
		{
			name:               "no force when reconnect already requested",
			lastOutputProgress: now.Add(-40 * time.Second),
			state:              StateRunning,
			reconnectRequested: true,
			want:               false,
		},
		{
			name:               "no force when state not running",
			lastOutputProgress: now.Add(-40 * time.Second),
			state:              StateReconnecting,
			reconnectRequested: false,
			want:               false,
		},
		{
			name:               "no force when timestamp is zero",
			lastOutputProgress: time.Time{},
			state:              StateRunning,
			reconnectRequested: false,
			want:               false,
		},
	}

	for _, testCase := range tests {
		t.Run(testCase.name, func(t *testing.T) {
			got := shouldForceNoOutputReconnect(
				now,
				testCase.lastOutputProgress,
				testCase.state,
				testCase.reconnectRequested,
				threshold,
			)
			if got != testCase.want {
				t.Fatalf("shouldForceNoOutputReconnect() = %v, want %v", got, testCase.want)
			}
		})
	}
}
