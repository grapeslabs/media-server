package archive

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
	"videostream/internal/logging"

	"videostream/internal/config"
	"videostream/internal/hlsarchive"
)

const (
	ffmpegCheckInterval = 60 * time.Second
	ffmpegStallChecks   = 5
)

var execCommand = exec.Command

func (m *Manager) StartConversion(task *DownloadTask, sc *config.StreamConfig) {
	go m.runConversion(task, sc)
}

func (m *Manager) runConversion(task *DownloadTask, sc *config.StreamConfig) {
	requestID := NormalizeRequestID(task.RequestID)
	outputPath := task.Path
	if outputPath == "" {
		outputPath = m.archivePathByRequestID(requestID)
		task.Path = outputPath
	}

	if err := os.MkdirAll(filepath.Dir(outputPath), 0755); err != nil {
		m.failTaskIfExists(requestID, "Failed to create archive directory", outputPath)
		return
	}
	if err := checkDirectoryWritable(filepath.Dir(outputPath)); err != nil {
		m.failTaskIfExists(requestID, "Insufficient disk space", outputPath)
		return
	}

	segments, err := hlsarchive.FindSegmentsInRange(sc, task.StartTime, task.EndTime)
	if err != nil {
		m.failTaskIfExists(requestID, "No chunks found in the specified time range", outputPath)
		return
	}

	concatFile, err := os.CreateTemp("", "ffmpeg_concat_*.txt")
	if err != nil {
		m.failTaskIfExists(requestID, "Failed to write temporary file", outputPath)
		return
	}
	concatPath := concatFile.Name()
	defer func() {
		_ = concatFile.Close()
		_ = os.Remove(concatPath)
	}()

	var content strings.Builder
	validChunkCount := 0
	for _, seg := range segments {
		absPath := filepath.Join(sc.OutputDir, filepath.FromSlash(seg.HourRel), seg.Entry.Filename)
		info, statErr := os.Stat(absPath)
		if statErr != nil || info.Size() <= 0 || info.IsDir() {
			continue
		}
		validChunkCount++
		_, _ = fmt.Fprintf(&content, "file '%s'\n", strings.ReplaceAll(absPath, "'", "'\\''"))
	}

	if validChunkCount == 0 {
		m.failTaskIfExists(requestID, "No valid chunks available for archive creation", outputPath)
		return
	}
	if _, err := concatFile.WriteString(content.String()); err != nil {
		m.failTaskIfExists(requestID, "Failed to write temporary file", outputPath)
		return
	}
	if err := concatFile.Close(); err != nil {
		m.failTaskIfExists(requestID, "Failed to write temporary file", outputPath)
		return
	}

	m.UpdateTaskStatus(requestID, StatusInProgress, "")

	cmd := execCommand("ffmpeg",
		"-hide_banner", "-loglevel", "quiet",
		"-f", "concat", "-safe", "0",
		"-i", concatPath,
		"-c", "copy",
		"-y", outputPath,
	)

	logging.Infof("archive.converter: starting ffmpeg for task %s", requestID)
	if err := cmd.Start(); err != nil {
		logging.Errorf("archive.converter: ffmpeg start failed for task %s: %v", requestID, err)
		m.failTaskIfExists(requestID, "FFmpeg failed: possible disk space or process termination issue", outputPath)
		return
	}
	m.RegisterProcess(requestID, cmd)
	defer m.UnregisterProcess(requestID, cmd)

	waitCh := make(chan error, 1)
	go func() {
		waitCh <- cmd.Wait()
	}()

	ticker := time.NewTicker(ffmpegCheckInterval)
	defer ticker.Stop()

	lastSize := int64(0)
	stallRemaining := ffmpegStallChecks

	for {
		select {
		case err := <-waitCh:
			if m.taskIsDeleting(requestID) {
				logging.Debugf("archive.converter: removing output for deleting task %s path=%s", requestID, outputPath)
				_ = os.Remove(outputPath)
				return
			}

			if err != nil {
				logging.Errorf("archive.converter: ffmpeg failed for task %s: %v", requestID, err)
				m.failTaskIfExists(requestID, "FFmpeg failed: possible disk space or process termination issue", outputPath)
				return
			}

			info, statErr := os.Stat(outputPath)
			if statErr == nil && info.Size() > 0 {
				logging.Infof("archive.converter: conversion completed for task %s", requestID)
				m.UpdateTaskStatus(requestID, StatusCompleted, "")
				return
			}
			m.failTaskIfExists(requestID, "Output file deleted during processing", outputPath)
			return

		case <-ticker.C:
			if m.taskIsDeleting(requestID) {
				m.StopProcess(requestID)
				logging.Debugf("archive.converter: removing output for deleting task %s path=%s", requestID, outputPath)
				_ = os.Remove(outputPath)
				return
			}

			if err := checkDirectoryWritable(filepath.Dir(outputPath)); err != nil {
				m.StopProcess(requestID)
				m.failTaskIfExists(requestID, "Insufficient disk space", outputPath)
				return
			}

			size := int64(0)
			if info, statErr := os.Stat(outputPath); statErr == nil {
				size = info.Size()
			}
			if size > lastSize {
				lastSize = size
				stallRemaining = ffmpegStallChecks
				continue
			}

			stallRemaining--
			if stallRemaining <= 0 {
				m.StopProcess(requestID)
				m.failTaskIfExists(requestID, "FFmpeg stalled: output file not growing for 5 minutes", outputPath)
				return
			}
		}
	}
}

func (m *Manager) taskIsDeleting(requestID string) bool {
	task, err := m.GetTask(requestID)
	if err != nil {
		return false
	}
	return task.Status == StatusDeleting || task.Status == StatusDeleted
}

func (m *Manager) failTaskIfExists(requestID, errMsg, _ string) {
	if m.TaskExists(requestID) {
		m.UpdateTaskStatus(requestID, StatusFailed, errMsg)
	}
}

func checkDirectoryWritable(dir string) error {
	tmp, err := os.CreateTemp(dir, ".archive_probe_*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	_, writeErr := tmp.Write([]byte{1})
	closeErr := tmp.Close()
	_ = os.Remove(name)
	if writeErr != nil {
		return writeErr
	}
	return closeErr
}
