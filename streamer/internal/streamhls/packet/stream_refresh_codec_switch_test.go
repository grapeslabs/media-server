package packet

import (
	"testing"
	"time"

	"github.com/asticode/go-astiav"
)

func TestRefreshStreamStateFromInputAACToMPEGSwitchStaysSuppressed(t *testing.T) {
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
	if changed {
		t.Fatalf("first mismatched metadata sample must not apply switch immediately")
	}
	if !pending {
		t.Fatalf("first mismatched metadata sample must arm pending codec switch")
	}
	if oldMedia != astiav.MediaTypeAudio || newMedia != astiav.MediaTypeAudio || oldCodec != astiav.CodecIDAac || newCodec != astiav.CodecIDMp2 {
		t.Fatalf("unexpected change tuple: %v/%v -> %v/%v", oldMedia, oldCodec, newMedia, newCodec)
	}
	if audio.CachedCodecID != astiav.CodecIDAac {
		t.Fatalf("cached codec must remain AAC while switch is pending, got %v", audio.CachedCodecID)
	}
	if audio.PendingAudioCodecID != astiav.CodecIDMp2 {
		t.Fatalf("pending codec must store MP2 while hold is not satisfied, got %v", audio.PendingAudioCodecID)
	}

	changed, pending, _, _, _, _ = RefreshStreamStateFromInput(audio, now.Add(19*time.Second))
	if changed || !pending {
		t.Fatalf("codec switch must remain pending before debounce hold; changed=%t pending=%t", changed, pending)
	}

	changed, pending, _, _, _, _ = RefreshStreamStateFromInput(audio, now.Add(21*time.Second))
	if changed || !pending {
		t.Fatalf("AAC -> MP2 switch must remain suppressed after debounce hold; changed=%t pending=%t", changed, pending)
	}
	if audio.CachedCodecID != astiav.CodecIDAac {
		t.Fatalf("cached codec must remain AAC while MP2 is suppressed, got %v", audio.CachedCodecID)
	}
	if audio.PendingAudioCodecID != astiav.CodecIDMp2 {
		t.Fatalf("pending codec must stay MP2 while suppressed, got %v", audio.PendingAudioCodecID)
	}
}

func TestRefreshStreamStateFromInputAudioCodecRollbackUsesExtendedHold(t *testing.T) {
	fc, streams := makeTestStreams(t, []testStreamDef{
		{media: astiav.MediaTypeAudio, codec: astiav.CodecIDMp2, sampleRate: 48000, channels: 2, timeBase: astiav.NewRational(1, 90000)},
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
	audio.LastAudioCodecSwitchAt = now
	audio.LastAudioCodecSwitchFrom = astiav.CodecIDAac
	audio.LastAudioCodecSwitchTo = astiav.CodecIDMp2
	audio.InputStream.CodecParameters().SetCodecID(astiav.CodecIDAac)
	changed, pending, _, _, _, _ := RefreshStreamStateFromInput(audio, now)
	if changed || !pending {
		t.Fatalf("browser-safe rollback sample inside guard window must stay pending; changed=%t pending=%t", changed, pending)
	}

	changed, pending, _, _, _, _ = RefreshStreamStateFromInput(audio, now.Add(29*time.Second))
	if changed || !pending {
		t.Fatalf("rollback must stay pending until guard window elapses; changed=%t pending=%t", changed, pending)
	}

	changed, pending, _, _, _, _ = RefreshStreamStateFromInput(audio, now.Add(31*time.Second))
	if !changed || pending {
		t.Fatalf("rollback must commit after guard window; changed=%t pending=%t", changed, pending)
	}
	if audio.CachedCodecID != astiav.CodecIDAac {
		t.Fatalf("cached codec must return to aac: got %v", audio.CachedCodecID)
	}
	if audio.PendingAudioCodecID != 0 {
		t.Fatalf("pending codec must stay cleared")
	}
}

func TestRefreshStreamStateFromInputClearsPendingWhenObservedCodecReturnsBeforeHold(t *testing.T) {
	fc, streams := makeTestStreams(t, []testStreamDef{
		{media: astiav.MediaTypeAudio, codec: astiav.CodecIDMp2, sampleRate: 48000, channels: 2, timeBase: astiav.NewRational(1, 90000)},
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
	audio.InputStream.CodecParameters().SetCodecID(astiav.CodecIDAac)
	changed, pending, _, _, _, _ := RefreshStreamStateFromInput(audio, now)
	if changed || !pending {
		t.Fatalf("first mismatch must arm pending state; changed=%t pending=%t", changed, pending)
	}

	audio.InputStream.CodecParameters().SetCodecID(astiav.CodecIDMp2)
	changed, pending, _, _, _, _ = RefreshStreamStateFromInput(audio, now.Add(200*time.Millisecond))
	if changed || pending {
		t.Fatalf("return to original codec before hold must clear pending without switch; changed=%t pending=%t", changed, pending)
	}
	if audio.CachedCodecID != astiav.CodecIDMp2 {
		t.Fatalf("cached codec must remain MP2 after transient mismatch, got %v", audio.CachedCodecID)
	}
	if audio.PendingAudioCodecID != 0 {
		t.Fatalf("pending codec must be cleared after transient mismatch rollback")
	}
}
