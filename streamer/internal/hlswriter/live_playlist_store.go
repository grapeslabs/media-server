package hlswriter

import (
	"fmt"
	"path/filepath"
	"strings"
	"sync"

	"videostream/internal/archiveindex"
	"videostream/internal/config"
	"videostream/internal/logging"
)

const livePlaylistWindowSize = 20

type livePlaylistEntry struct {
	Content       string
	Playlist      []string
	MediaSequence int64
}

type LivePlaylistStore struct {
	mu    sync.RWMutex
	items map[string]livePlaylistEntry
}

func newLivePlaylistStore() *LivePlaylistStore {
	return &LivePlaylistStore{
		items: make(map[string]livePlaylistEntry),
	}
}

var GlobalLivePlaylistStore = newLivePlaylistStore()

func (s *LivePlaylistStore) Store(streamUID string, playlist []string, mediaSequence int64) {
	if s == nil {
		return
	}
	streamUID = strings.TrimSpace(streamUID)
	if streamUID == "" {
		return
	}
	if mediaSequence < 0 {
		mediaSequence = 0
	}
	playlistCopy := append([]string(nil), playlist...)
	content := strings.Join(playlistCopy, "\n")
	if content != "" {
		content += "\n"
	}
	s.mu.Lock()
	s.items[streamUID] = livePlaylistEntry{
		Content:       content,
		Playlist:      playlistCopy,
		MediaSequence: mediaSequence,
	}
	s.mu.Unlock()
}

func (s *LivePlaylistStore) Load(streamUID string) (string, bool) {
	if s == nil {
		return "", false
	}
	streamUID = strings.TrimSpace(streamUID)
	if streamUID == "" {
		return "", false
	}
	s.mu.RLock()
	entry, ok := s.items[streamUID]
	s.mu.RUnlock()
	if !ok {
		return "", false
	}
	return entry.Content, true
}

func (s *LivePlaylistStore) LoadForRestore(streamUID string) ([]string, int64, bool) {
	if s == nil {
		return nil, 0, false
	}
	streamUID = strings.TrimSpace(streamUID)
	if streamUID == "" {
		return nil, 0, false
	}
	s.mu.RLock()
	entry, ok := s.items[streamUID]
	s.mu.RUnlock()
	if !ok {
		return nil, 0, false
	}
	playlist := append([]string(nil), entry.Playlist...)
	return playlist, entry.MediaSequence, true
}

func (s *LivePlaylistStore) Delete(streamUID string) {
	if s == nil {
		return
	}
	streamUID = strings.TrimSpace(streamUID)
	if streamUID == "" {
		return
	}
	s.mu.Lock()
	delete(s.items, streamUID)
	s.mu.Unlock()
}

func DeleteLivePlaylistSnapshot(streamUID string) {
	GlobalLivePlaylistStore.Delete(streamUID)
}

func LoadLiveManifestContent(sc *config.StreamConfig) (string, bool) {
	if sc == nil {
		return "", false
	}
	if content, ok := GlobalLivePlaylistStore.Load(sc.StreamUID); ok {
		return content, true
	}
	if err := hydrateLivePlaylistStoreFromIndex(sc); err != nil {
		logging.Warnf("hls.playlist.bootstrap_err uid=%s output=%s err=%v", sc.StreamUID, sc.OutputDir, err)
		return "", false
	}
	return GlobalLivePlaylistStore.Load(sc.StreamUID)
}

func restoreLivePlaylistFromStoreOrIndex(seg *SegmentState, sc *config.StreamConfig) bool {
	if seg == nil || sc == nil {
		return false
	}
	if playlist, mediaSequence, ok := GlobalLivePlaylistStore.LoadForRestore(sc.StreamUID); ok {
		seg.LivePlaylist = playlist
		seg.MediaSequence = mediaSequence
		return true
	}
	if err := hydrateLivePlaylistStoreFromIndex(sc); err != nil {
		logging.Warnf("hls.playlist.restore_bootstrap_err uid=%s output=%s err=%v", sc.StreamUID, sc.OutputDir, err)
		return false
	}
	playlist, mediaSequence, ok := GlobalLivePlaylistStore.LoadForRestore(sc.StreamUID)
	if !ok {
		return false
	}
	seg.LivePlaylist = playlist
	seg.MediaSequence = mediaSequence
	return true
}

func hydrateLivePlaylistStoreFromIndex(sc *config.StreamConfig) error {
	if sc == nil {
		return fmt.Errorf("nil stream config")
	}
	if strings.TrimSpace(sc.StreamUID) == "" {
		return nil
	}
	if strings.TrimSpace(sc.OutputDir) == "" {
		return nil
	}

	idx, err := archiveindex.Acquire(sc.OutputDir)
	if err != nil {
		return err
	}
	defer func() {
		if relErr := archiveindex.Release(sc.OutputDir); relErr != nil {
			logging.Warnf("hls.playlist.bootstrap_release_err uid=%s output=%s err=%v", sc.StreamUID, sc.OutputDir, relErr)
		}
	}()

	liveState, hasLiveState, err := idx.GetLiveState(nil)
	if err != nil {
		return err
	}
	if hasLiveState && strings.TrimSpace(liveState.PlaylistSnapshot) != "" {
		playlist := parseLivePlaylistSnapshot(liveState.PlaylistSnapshot)
		if len(playlist) > 0 {
			GlobalLivePlaylistStore.Store(sc.StreamUID, playlist, liveState.MediaSequence)
			return nil
		}
	}

	if sc.ArchiveDisabled {
		return nil
	}

	segments, err := idx.QueryLatestSegments(nil, livePlaylistWindowSize)
	if err != nil {
		return err
	}
	if len(segments) == 0 {
		return nil
	}

	mediaSequence := liveState.MediaSequence
	if !hasLiveState || mediaSequence <= 0 {
		fallback := deriveLiveMediaSequenceFallback(segments)
		if fallback > mediaSequence {
			mediaSequence = fallback
		}
	}

	playlist := buildLivePlaylistFromIndexSegments(sc, segments, mediaSequence)
	if len(playlist) == 0 {
		return nil
	}
	GlobalLivePlaylistStore.Store(sc.StreamUID, playlist, mediaSequence)
	return nil
}

func parseLivePlaylistSnapshot(snapshot string) []string {
	snapshot = strings.ReplaceAll(snapshot, "\r\n", "\n")
	rawLines := strings.Split(snapshot, "\n")
	playlist := make([]string, 0, len(rawLines))
	for _, line := range rawLines {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		playlist = append(playlist, line)
	}
	return playlist
}

func deriveLiveMediaSequenceFallback(segments []archiveindex.SegmentRecord) int64 {
	if len(segments) == 0 {
		return 0
	}
	firstID := segments[0].ID
	if firstID <= 1 {
		return 0
	}
	return firstID - 1
}

func buildLivePlaylistFromIndexSegments(sc *config.StreamConfig, segments []archiveindex.SegmentRecord, mediaSequence int64) []string {
	if len(segments) == 0 {
		return nil
	}
	targetDuration := 1
	if sc != nil && sc.SegmentDuration > 0 {
		targetDuration = sc.SegmentDuration
	}
	state := &SegmentState{
		MediaSequence: mediaSequence,
	}
	InitLivePlaylist(state, targetDuration)

	prevDiscontinuity := false
	for i, item := range segments {
		if item.Discontinuity && (i == 0 || !prevDiscontinuity) {
			state.LivePlaylist = append(state.LivePlaylist, "#EXT-X-DISCONTINUITY")
		}
		duration := float64(item.DurationMS) / 1000.0
		if duration <= 0 {
			duration = 0.001
		}
		state.LivePlaylist = append(state.LivePlaylist,
			fmt.Sprintf("#EXTINF:%.3f,", duration),
			filepath.ToSlash(item.RelativePath),
		)
		prevDiscontinuity = item.Discontinuity
	}
	state.LivePlaylist = trimLivePlaylist(state, targetDuration)
	ensureLiveTargetDuration(state, sc)
	return append([]string(nil), state.LivePlaylist...)
}
