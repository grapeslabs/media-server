package hlswriter

import (
	"fmt"
	"io/ioutil"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"videostream/internal/logging"

	"videostream/internal/config"
)

func InitLivePlaylist(seg *SegmentState, targetDur int) {
	seg.LivePlaylist = []string{
		"#EXTM3U",
		"#EXT-X-VERSION:8",
		fmt.Sprintf("#EXT-X-TARGETDURATION:%d", targetDur),
		fmt.Sprintf("#EXT-X-MEDIA-SEQUENCE:%d", seg.MediaSequence),
		"#EXT-X-PLAYLIST-TYPE:LIVE",
	}
}

func lastNonEmptyLine(lines []string) string {
	for i := len(lines) - 1; i >= 0; i-- {
		l := strings.TrimSpace(lines[i])
		if l != "" {
			return l
		}
	}
	return ""
}

func loadLivePlaylistIfExists(seg *SegmentState, sc *config.StreamConfig) {
	if seg == nil || sc == nil || sc.OutputDir == "" {
		return
	}
	playlistPath := filepath.Join(sc.OutputDir, "index.m3u8")
	data, err := ioutil.ReadFile(playlistPath)
	if err != nil {
		InitLivePlaylist(seg, sc.SegmentDuration)
		seg.Resumed = false
		return
	}
	lines := strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")
	trimmed := make([]string, 0, len(lines))
	for _, l := range lines {
		if l == "" {
			continue
		}
		trimmed = append(trimmed, l)
	}
	headerEnd := findFirstExtinfIndex(trimmed)
	cleaned := cleanDiscontinuities(trimmed, headerEnd)
	seg.LivePlaylist = cleaned
	seg.Resumed = true

	for _, l := range cleaned {
		if strings.HasPrefix(l, "#EXT-X-MEDIA-SEQUENCE:") {
			var seq int64
			if _, err := fmt.Sscanf(l, "#EXT-X-MEDIA-SEQUENCE:%d", &seq); err == nil {
				seg.MediaSequence = seq
			}
			break
		}
	}
}

func findFirstExtinfIndex(pl []string) int {
	for i, l := range pl {
		if strings.HasPrefix(l, "#EXTINF:") {
			return i
		}
	}
	return -1
}

func trimLivePlaylist(state *SegmentState, targetDur int) []string {
	playlist := state.LivePlaylist
	firstInf := findFirstExtinfIndex(playlist)
	if firstInf == -1 {
		return cleanDiscontinuities(playlist, 0)
	}

	content := playlist[firstInf:]
	var infPositions []int
	for j, l := range content {
		if strings.HasPrefix(l, "#EXTINF:") {
			infPositions = append(infPositions, j)
		}
	}

	maxSegments := 20
	numSegments := len(infPositions)
	if numSegments <= maxSegments {
		return cleanDiscontinuities(playlist, firstInf)
	}

	startPos := infPositions[numSegments-maxSegments]
	if startPos > 0 && strings.HasPrefix(content[startPos-1], "#EXT-X-DISCONTINUITY") {
		startPos--
	}

	keptContent := content[startPos:]
	newPlaylist := append(playlist[:firstInf], keptContent...)

	numRemoved := numSegments - maxSegments
	state.MediaSequence += int64(numRemoved)
	for i, l := range newPlaylist {
		if strings.HasPrefix(l, "#EXT-X-MEDIA-SEQUENCE:") {
			newPlaylist[i] = fmt.Sprintf("#EXT-X-MEDIA-SEQUENCE:%d", state.MediaSequence)
			break
		}
	}

	return cleanDiscontinuities(newPlaylist, firstInf)
}

func cleanDiscontinuities(pl []string, headerEnd int) []string {
	if len(pl) == 0 {
		return pl
	}
	firstInf := findFirstExtinfIndex(pl)
	if firstInf == -1 {
		res := make([]string, 0, len(pl))
		prevWasDis := false
		for _, line := range pl {
			ln := strings.TrimSpace(line)
			if ln == "#EXT-X-DISCONTINUITY" {
				if prevWasDis {
					continue
				}
				res = append(res, ln)
				prevWasDis = true
				continue
			}
			prevWasDis = false
			res = append(res, line)
		}
		return res
	}

	if headerEnd < 0 || headerEnd > firstInf {
		headerEnd = firstInf
	}

	res := make([]string, 0, len(pl))
	for i := 0; i < headerEnd; i++ {
		ln := strings.TrimSpace(pl[i])
		if ln == "#EXT-X-DISCONTINUITY" {
			continue
		}
		res = append(res, pl[i])
	}

	hasDisInHeader := false
	for i := 0; i < headerEnd; i++ {
		if strings.TrimSpace(pl[i]) == "#EXT-X-DISCONTINUITY" {
			hasDisInHeader = true
			break
		}
	}
	if hasDisInHeader {
		res = append(res, "#EXT-X-DISCONTINUITY")
	}

	prevWasDiscont := len(res) > 0 && strings.TrimSpace(res[len(res)-1]) == "#EXT-X-DISCONTINUITY"
	for i := headerEnd; i < len(pl); i++ {
		line := strings.TrimSpace(pl[i])
		if line == "#EXT-X-DISCONTINUITY" {
			if prevWasDiscont {
				continue
			}
			res = append(res, line)
			prevWasDiscont = true
			continue
		}
		prevWasDiscont = false
		res = append(res, pl[i])
	}
	return res
}

func maxExtinfDuration(playlist []string) float64 {
	maxDur := 0.0
	for _, line := range playlist {
		if !strings.HasPrefix(line, "#EXTINF:") {
			continue
		}
		raw := strings.TrimPrefix(line, "#EXTINF:")
		if comma := strings.IndexByte(raw, ','); comma >= 0 {
			raw = raw[:comma]
		}
		dur, err := strconv.ParseFloat(strings.TrimSpace(raw), 64)
		if err != nil {
			continue
		}
		if dur > maxDur {
			maxDur = dur
		}
	}
	return maxDur
}

func dynamicTargetDuration(playlist []string, fallback int) int {
	target := fallback
	if target <= 0 {
		target = 1
	}
	maxDur := maxExtinfDuration(playlist)
	if maxDur <= 0 {
		return target
	}
	ceilDur := int(math.Ceil(maxDur))
	if ceilDur < 1 {
		ceilDur = 1
	}
	return ceilDur
}

func ensureLiveTargetDuration(seg *SegmentState, sc *config.StreamConfig) {
	if seg == nil || len(seg.LivePlaylist) == 0 {
		return
	}
	target := 1
	if sc != nil {
		target = dynamicTargetDuration(seg.LivePlaylist, sc.SegmentDuration)
	} else {
		target = dynamicTargetDuration(seg.LivePlaylist, 1)
	}
	line := fmt.Sprintf("#EXT-X-TARGETDURATION:%d", target)
	for i, l := range seg.LivePlaylist {
		if strings.HasPrefix(l, "#EXT-X-TARGETDURATION:") {
			seg.LivePlaylist[i] = line
			return
		}
	}

	insertPos := len(seg.LivePlaylist)
	for i, l := range seg.LivePlaylist {
		if strings.HasPrefix(l, "#EXT-X-VERSION:") {
			insertPos = i + 1
			break
		}
		if strings.HasPrefix(l, "#EXT-X-MEDIA-SEQUENCE:") {
			insertPos = i
			break
		}
	}

	if insertPos >= len(seg.LivePlaylist) {
		seg.LivePlaylist = append(seg.LivePlaylist, line)
		return
	}
	seg.LivePlaylist = append(seg.LivePlaylist[:insertPos], append([]string{line}, seg.LivePlaylist[insertPos:]...)...)
}

func generateSegmentNameAt(dir string, t time.Time, attempts int) (string, error) {
	base := t.Format("segment_2006-01-02_15-04-05.ts")
	candidate := base
	full := filepath.Join(dir, candidate)

	if _, err := os.Stat(full); os.IsNotExist(err) {
		return candidate, nil
	}

	nameNoExt := strings.TrimSuffix(base, ".ts")
	for i := 1; i <= attempts; i++ {
		candidate = fmt.Sprintf("%s-%03d.ts", nameNoExt, i)
		full = filepath.Join(dir, candidate)
		if _, err := os.Stat(full); os.IsNotExist(err) {
			return candidate, nil
		}
	}
	return "", fmt.Errorf("no free name after %d attempts", attempts)
}

func generateSegmentName(dir string, attempts int) (string, error) {
	return generateSegmentNameAt(dir, time.Now(), attempts)
}

func buildHourRel(t time.Time) string {
	local := t.Local()
	year, month, day := local.Date()
	hour := local.Hour()
	return fmt.Sprintf("%04d/%02d/%02d/%02d", year, int(month), day, hour)
}

// saves the live HLS manifest to disk atomically.
func WriteLivePlaylist(seg *SegmentState, sc *config.StreamConfig) {
	if seg == nil || sc == nil || sc.OutputDir == "" {
		return
	}
	if !dirExists(sc.OutputDir) {
		return
	}
	ensureLiveTargetDuration(seg, sc)
	playlistPath := filepath.Join(sc.OutputDir, "index.m3u8")
	content := strings.Join(seg.LivePlaylist, "\n") + "\n"

	tmp := playlistPath + tmpSuffix
	if err := ioutil.WriteFile(tmp, []byte(content), 0644); err != nil {
		logging.Errorf("hls.playlist.write_tmp_err uid=%s path=%s tmp=%s err=%v", sc.StreamUID, playlistPath, tmp, err)
		_ = os.Remove(tmp)
		return
	}
	if err := os.Rename(tmp, playlistPath); err != nil {
		logging.Errorf("hls.playlist.rename_err uid=%s path=%s tmp=%s err=%v", sc.StreamUID, playlistPath, tmp, err)
		_ = os.Remove(tmp)
		return
	}
	logging.Debugf("hls.playlist.updated uid=%s path=%s", sc.StreamUID, playlistPath)
}
