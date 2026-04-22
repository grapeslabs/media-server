package rtsp

import (
	"testing"

	"github.com/asticode/go-astiav"
)

func TestSafeTimeBaseUsesFallbackForInvalidValues(t *testing.T) {
	tests := []struct {
		name    string
		tb      astiav.Rational
		wantNum int64
		wantDen int64
	}{
		{
			name:    "zero values",
			tb:      astiav.NewRational(0, 0),
			wantNum: 1,
			wantDen: 90000,
		},
		{
			name:    "zero denominator",
			tb:      astiav.NewRational(1, 0),
			wantNum: 1,
			wantDen: 90000,
		},
		{
			name:    "negative numerator",
			tb:      astiav.NewRational(-1, 90000),
			wantNum: 1,
			wantDen: 90000,
		},
		{
			name:    "valid timebase",
			tb:      astiav.NewRational(1, 90000),
			wantNum: 1,
			wantDen: 90000,
		},
	}

	for _, testCase := range tests {
		t.Run(testCase.name, func(t *testing.T) {
			num, den := safeTimeBase(testCase.tb)
			if num != testCase.wantNum || den != testCase.wantDen {
				t.Fatalf("safeTimeBase() = (%d, %d), want (%d, %d)", num, den, testCase.wantNum, testCase.wantDen)
			}
		})
	}
}
