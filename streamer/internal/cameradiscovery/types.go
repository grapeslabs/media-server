package cameradiscovery

import (
	"errors"
	"time"

	"videostream/internal/cameradiscovery/netutil"
)

type ScanStatus string

const (
	ScanStatusRunning   ScanStatus = "running"
	ScanStatusCompleted ScanStatus = "completed"
	ScanStatusFailed    ScanStatus = "failed"
	ScanStatusCanceled  ScanStatus = "canceled"
)

var (
	ErrScanDisabled   = errors.New("camera scan is disabled")
	ErrTooManyScans   = errors.New("too many concurrent scans")
	ErrInvalidRange   = netutil.ErrInvalidRange
	ErrScanNotFound   = errors.New("scan not found")
	ErrScanNotRunning = errors.New("scan is not running")
)

type Summary struct {
	HostsTotal      int `json:"hostsTotal"`
	HostsProcessed  int `json:"hostsProcessed"`
	HostsReachable  int `json:"hostsReachable"`
	CamerasFound    int `json:"camerasFound"`
	ScreenshotsDone int `json:"screenshotsDone"`
	ErrorsCount     int `json:"errorsCount"`
}

type CameraResult struct {
	CameraID            string   `json:"cameraId"`
	IPAddress           string   `json:"ipAddress"`
	Port                int      `json:"port"`
	MACAddress          string   `json:"macAddress"`
	Model               string   `json:"model"`
	Vendor              string   `json:"vendor"`
	StreamURL           string   `json:"streamUrl"`
	IsPasswordProtected bool     `json:"isPasswordProtected"`
	HasScreenshot       bool     `json:"hasScreenshot"`
	ScreenshotURL       string   `json:"screenshotUrl"`
	DetectedProtocols   []string `json:"detectedProtocols"`
}

type ScanTask struct {
	ScanID       string         `json:"scanId"`
	NetworkRange string         `json:"networkRange"`
	Status       ScanStatus     `json:"status"`
	Progress     int            `json:"progress"`
	StartedAt    time.Time      `json:"startedAt"`
	FinishedAt   *time.Time     `json:"finishedAt,omitempty"`
	Error        string         `json:"error,omitempty"`
	Summary      Summary        `json:"summary"`
	Cameras      []CameraResult `json:"cameras"`
	Warnings     []string       `json:"warnings,omitempty"`
}

type ManagerConfig struct {
	Enabled        bool
	StatusDir      string
	ScreenshotDir  string
	MaxHosts       int
	MaxConcurrent  int
	HostWorkers    int
	PortTimeout    time.Duration
	ProbeTimeout   time.Duration
	ResultTTL      time.Duration
	PrivateOnly    bool
	CommonPorts    []int
	CleanupEvery   time.Duration
	ScreenshotBase string
}
