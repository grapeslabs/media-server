package streamtranscode

import (
	"testing"
	"time"
)

func TestShouldReportTranscodeNoOutput(t *testing.T) {
	now := time.Now()
	threshold := 30 * time.Second
	warnInterval := 10 * time.Second

	tests := []struct {
		name          string
		noOutputSince time.Time
		lastWarnAt    time.Time
		wantReport    bool
	}{
		{
			name:          "report when no output after threshold",
			noOutputSince: now.Add(-35 * time.Second),
			lastWarnAt:    time.Time{},
			wantReport:    true,
		},
		{
			name:          "do not report before threshold",
			noOutputSince: now.Add(-5 * time.Second),
			lastWarnAt:    time.Time{},
			wantReport:    false,
		},
		{
			name:          "do not report when warn was recently emitted",
			noOutputSince: now.Add(-60 * time.Second),
			lastWarnAt:    now.Add(-5 * time.Second),
			wantReport:    false,
		},
		{
			name:          "do not report without no-output window",
			noOutputSince: time.Time{},
			lastWarnAt:    time.Time{},
			wantReport:    false,
		},
	}

	for _, testCase := range tests {
		t.Run(testCase.name, func(t *testing.T) {
			got, _ := shouldReportTranscodeNoOutput(
				now,
				testCase.noOutputSince,
				testCase.lastWarnAt,
				threshold,
				warnInterval,
			)
			if got != testCase.wantReport {
				t.Fatalf("shouldReportTranscodeNoOutput() = %v, want %v", got, testCase.wantReport)
			}
		})
	}
}
