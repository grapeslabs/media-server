package hlsbitrate

import (
	"math"
	"sync"
	"time"
)

const (
	ignoreStartDuration = 20 * time.Second
	sampleWindow        = 3
)

type bitrateSample struct {
	bytes       int64
	durationSec float64
}

type bitrateState struct {
	resetAt     time.Time
	samples     []bitrateSample
	currentKbps int64
}

var bitrateRegistry = struct {
	mu     sync.RWMutex
	states map[string]*bitrateState
}{
	states: make(map[string]*bitrateState),
}

func ResetBitrate(streamUID string) {
	ResetBitrateAt(streamUID, time.Now())
}

func ResetBitrateAt(streamUID string, at time.Time) {
	if streamUID == "" {
		return
	}
	if at.IsZero() {
		at = time.Now()
	}

	bitrateRegistry.mu.Lock()
	defer bitrateRegistry.mu.Unlock()

	st, ok := bitrateRegistry.states[streamUID]
	if !ok {
		st = &bitrateState{}
		bitrateRegistry.states[streamUID] = st
	}

	st.resetAt = at
	st.samples = nil
	st.currentKbps = 0
}

func DeleteBitrate(streamUID string) {
	if streamUID == "" {
		return
	}
	bitrateRegistry.mu.Lock()
	defer bitrateRegistry.mu.Unlock()
	delete(bitrateRegistry.states, streamUID)
}

func AddBitrateSample(streamUID string, bytes int64, durationSec float64) {
	AddBitrateSampleAt(streamUID, bytes, durationSec, time.Now())
}

func AddBitrateSampleAt(streamUID string, bytes int64, durationSec float64, closedAt time.Time) {
	if streamUID == "" || bytes <= 0 || durationSec <= 0 {
		return
	}
	if closedAt.IsZero() {
		closedAt = time.Now()
	}

	bitrateRegistry.mu.Lock()
	defer bitrateRegistry.mu.Unlock()

	st, ok := bitrateRegistry.states[streamUID]
	if !ok {
		st = &bitrateState{resetAt: closedAt}
		bitrateRegistry.states[streamUID] = st
	}
	if st.resetAt.IsZero() {
		st.resetAt = closedAt
	}

	if closedAt.Before(st.resetAt.Add(ignoreStartDuration)) {
		return
	}

	st.samples = append(st.samples, bitrateSample{
		bytes:       bytes,
		durationSec: durationSec,
	})
	if len(st.samples) > sampleWindow {
		st.samples = st.samples[len(st.samples)-sampleWindow:]
	}
	if len(st.samples) < sampleWindow {
		return
	}

	var totalBytes int64
	var totalDuration float64
	for _, smp := range st.samples {
		totalBytes += smp.bytes
		totalDuration += smp.durationSec
	}
	if totalDuration <= 0 {
		return
	}

	kbps := (float64(totalBytes) * 8.0 / totalDuration) / 1000.0
	st.currentKbps = int64(math.Round(kbps))
}

func GetBitrateKbps(streamUID string) int64 {
	if streamUID == "" {
		return 0
	}

	bitrateRegistry.mu.RLock()
	defer bitrateRegistry.mu.RUnlock()

	st, ok := bitrateRegistry.states[streamUID]
	if !ok || st == nil {
		return 0
	}
	return st.currentKbps
}
