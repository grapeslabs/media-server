package packet

import (
	"testing"
	"time"

	"github.com/asticode/go-astiav"
)

func TestRefreshStreamStateFromInputAudioCodecSwitchDebouncesBeforeCommit(t *testing.T) {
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
		t.Fatalf("first mismatched packet must not apply switch immediately")
	}
	if !pending {
		t.Fatalf("first mismatched packet must arm pending codec switch")
	}
	if oldMedia != astiav.MediaTypeAudio || newMedia != astiav.MediaTypeAudio || oldCodec != astiav.CodecIDAac || newCodec != astiav.CodecIDMp2 {
		t.Fatalf("unexpected change tuple: %v/%v -> %v/%v", oldMedia, oldCodec, newMedia, newCodec)
	}
	if audio.CachedCodecID != astiav.CodecIDAac {
		t.Fatalf("cached codec must remain AAC while switch is pending: got %v", audio.CachedCodecID)
	}
	if audio.PendingAudioCodecID != astiav.CodecIDMp2 {
		t.Fatalf("pending codec must store observed MP2 while hold is not satisfied, got %v", audio.PendingAudioCodecID)
	}
	if audio.PendingAudioCodecSince.IsZero() {
		t.Fatalf("pending codec switch must record pending since timestamp")
	}

	changed, pending, _, _, _, _ = RefreshStreamStateFromInput(audio, now.Add(300*time.Millisecond))
	if changed {
		t.Fatalf("codec switch must stay pending before debounce hold elapses")
	}
	if !pending {
		t.Fatalf("codec switch must remain pending before debounce hold elapses")
	}
	if audio.CachedCodecID != astiav.CodecIDAac {
		t.Fatalf("cached codec must still be AAC before hold elapses, got %v", audio.CachedCodecID)
	}

	changed, pending, _, _, _, _ = RefreshStreamStateFromInput(audio, now.Add(600*time.Millisecond))
	if !changed || pending {
		t.Fatalf("codec switch must be committed after debounce hold; changed=%t pending=%t", changed, pending)
	}
	if audio.CachedCodecID != astiav.CodecIDMp2 {
		t.Fatalf("cached codec must be switched to MP2 after hold, got %v", audio.CachedCodecID)
	}
	if audio.PendingAudioCodecID != 0 {
		t.Fatalf("pending codec must be cleared after commit")
	}
}

func TestRefreshStreamStateFromInputAudioCodecRollbackUsesExtendedHold(t *testing.T) {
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
	if changed || !pending {
		t.Fatalf("first switch sample must be pending; changed=%t pending=%t", changed, pending)
	}
	changed, pending, _, _, _, _ = RefreshStreamStateFromInput(audio, now.Add(700*time.Millisecond))
	if !changed || pending {
		t.Fatalf("switch to mp2 must commit after hold; changed=%t pending=%t", changed, pending)
	}

	audio.InputStream.CodecParameters().SetCodecID(astiav.CodecIDAac)
	changed, pending, _, _, _, _ = RefreshStreamStateFromInput(audio, now.Add(800*time.Millisecond))
	if changed || !pending {
		t.Fatalf("rollback sample inside guard window must stay pending; changed=%t pending=%t", changed, pending)
	}

	changed, pending, _, _, _, _ = RefreshStreamStateFromInput(audio, now.Add(2*time.Second))
	if changed || !pending {
		t.Fatalf("rollback must stay pending until guard window elapses; changed=%t pending=%t", changed, pending)
	}

	changed, pending, _, _, _, _ = RefreshStreamStateFromInput(audio, now.Add(4*time.Second))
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
	if changed || !pending {
		t.Fatalf("first mismatch must arm pending state; changed=%t pending=%t", changed, pending)
	}

	audio.InputStream.CodecParameters().SetCodecID(astiav.CodecIDAac)
	changed, pending, _, _, _, _ = RefreshStreamStateFromInput(audio, now.Add(200*time.Millisecond))
	if changed || pending {
		t.Fatalf("return to original codec before hold must clear pending without switch; changed=%t pending=%t", changed, pending)
	}
	if audio.CachedCodecID != astiav.CodecIDAac {
		t.Fatalf("cached codec must remain AAC after transient mismatch, got %v", audio.CachedCodecID)
	}
	if audio.PendingAudioCodecID != 0 {
		t.Fatalf("pending codec must be cleared after transient mismatch rollback")
	}
}
