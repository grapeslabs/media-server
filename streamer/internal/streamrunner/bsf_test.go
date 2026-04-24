package streamrunner

import (
	"testing"

	"github.com/asticode/go-astiav"
)

func TestShouldUseMP4ToAnnexB(t *testing.T) {
	tests := []struct {
		name           string
		codecID        astiav.CodecID
		naluLengthSize int
		want           bool
	}{
		{
			name:           "h264 avcc length size 4",
			codecID:        astiav.CodecIDH264,
			naluLengthSize: 4,
			want:           true,
		},
		{
			name:           "hevc hevcc length size 2",
			codecID:        astiav.CodecIDHevc,
			naluLengthSize: 2,
			want:           true,
		},
		{
			name:           "h264 annexb length size unknown",
			codecID:        astiav.CodecIDH264,
			naluLengthSize: 0,
			want:           false,
		},
		{
			name:           "hevc annexb length size unknown",
			codecID:        astiav.CodecIDHevc,
			naluLengthSize: 0,
			want:           false,
		},
		{
			name:           "audio codec",
			codecID:        astiav.CodecIDAac,
			naluLengthSize: 4,
			want:           false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := shouldUseMP4ToAnnexB(tc.codecID, tc.naluLengthSize)
			if got != tc.want {
				t.Fatalf("shouldUseMP4ToAnnexB(%v, %d) = %t, want %t", tc.codecID, tc.naluLengthSize, got, tc.want)
			}
		})
	}
}

