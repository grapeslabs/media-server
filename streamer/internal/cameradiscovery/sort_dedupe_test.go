package cameradiscovery

import "testing"

func TestDedupeAndSortCameras(t *testing.T) {
	in := []CameraResult{
		{IPAddress: "192.168.1.20", Port: 554, StreamURL: "rtsp://192.168.1.20:554/stream1"},
		{IPAddress: "192.168.1.10", Port: 80, StreamURL: "http://192.168.1.10/"},
		{IPAddress: "192.168.1.20", Port: 554, StreamURL: "rtsp://192.168.1.20:554/stream1"},
		{IPAddress: "192.168.1.20", Port: 8554, StreamURL: "rtsp://192.168.1.20:8554/live"},
	}
	out := dedupeAndSortCameras(in)
	if len(out) != 3 {
		t.Fatalf("expected 3 unique cameras, got %d", len(out))
	}
	if out[0].IPAddress != "192.168.1.10" || out[0].Port != 80 {
		t.Fatalf("unexpected first item: %+v", out[0])
	}
	if out[1].Port != 554 || out[2].Port != 8554 {
		t.Fatalf("unexpected ordering: %+v", out)
	}
}

