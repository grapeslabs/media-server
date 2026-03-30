package packet

import (
	"testing"
	"time"

	"github.com/asticode/go-astiav"
)

func TestRefreshStreamStateFromInputAppliesAudioCodecSwitchImmediately(t *testing.T) {
	fc, streams := makeTestStreams(t, []testStreamDef{
		{media: astiav.MediaTypeAudio, codec: astiav.CodecIDAac, sampleRate: 48000, channels: 2, timeBase: astiav.NewRational(1, 90000)},
	})
	defer fc.Free()

	var audio *StreamState
	for _, ss := range streams {
		audio = ss
	}
	if audio == nil || audio.InputStream == nil {
		t.Fatalf("audio stream not initialized")
	}

	now := time.Now()
	audio.InputStream.CodecParameters().SetCodecID(astiav.CodecIDMp2)

	changed, pending, oldMedia, oldCodec, newMedia, newCodec := RefreshStreamStateFromInput(audio, now)
	if !changed {
		t.Fatalf("switch must be applied immediately")
	}
	if pending {
		t.Fatalf("pending state must not be used for codec switch")
	}
	if oldMedia != astiav.MediaTypeAudio || newMedia != astiav.MediaTypeAudio || oldCodec != astiav.CodecIDAac || newCodec != astiav.CodecIDMp2 {
		t.Fatalf("unexpected change tuple: %v/%v -> %v/%v", oldMedia, oldCodec, newMedia, newCodec)
	}
	if audio.CachedCodecID != astiav.CodecIDMp2 {
		t.Fatalf("cached codec must be switched immediately: got %v", audio.CachedCodecID)
	}
	if audio.PendingAudioCodecID != 0 {
		t.Fatalf("pending codec must remain cleared")
	}
}

func TestRefreshStreamStateFromInputCodecReturnWithoutPending(t *testing.T) {
	fc, streams := makeTestStreams(t, []testStreamDef{
		{media: astiav.MediaTypeAudio, codec: astiav.CodecIDAac, sampleRate: 48000, channels: 2, timeBase: astiav.NewRational(1, 90000)},
	})
	defer fc.Free()

	var audio *StreamState
	for _, ss := range streams {
		audio = ss
	}
	if audio == nil || audio.InputStream == nil {
		t.Fatalf("audio stream not initialized")
	}

	now := time.Now()
	audio.InputStream.CodecParameters().SetCodecID(astiav.CodecIDMp2)
	changed, pending, _, _, _, _ := RefreshStreamStateFromInput(audio, now)
	if !changed || pending {
		t.Fatalf("expected immediate switch to mp2 without pending")
	}

	audio.InputStream.CodecParameters().SetCodecID(astiav.CodecIDAac)
	changed, pending, _, _, _, _ = RefreshStreamStateFromInput(audio, now.Add(300*time.Millisecond))
	if !changed || pending {
		t.Fatalf("expected immediate switch back to aac")
	}
	if audio.CachedCodecID != astiav.CodecIDAac {
		t.Fatalf("cached codec must return to aac: got %v", audio.CachedCodecID)
	}
	if audio.PendingAudioCodecID != 0 {
		t.Fatalf("pending codec must stay cleared")
	}
}
