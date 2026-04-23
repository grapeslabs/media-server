package stream

import "testing"

func TestParseProcIOMetrics(t *testing.T) {
	metrics := parseProcIOMetrics(map[string]string{
		"read_bytes":            "12345",
		"write_bytes":           "67890",
		"cancelled_write_bytes": "321",
	})

	if metrics.readBytes != 12345 {
		t.Fatalf("readBytes = %d, want 12345", metrics.readBytes)
	}
	if metrics.writeBytes != 67890 {
		t.Fatalf("writeBytes = %d, want 67890", metrics.writeBytes)
	}
	if metrics.cancelledWriteBytes != 321 {
		t.Fatalf("cancelledWriteBytes = %d, want 321", metrics.cancelledWriteBytes)
	}
}

func TestParseProcIOMetricsIgnoresInvalidValues(t *testing.T) {
	metrics := parseProcIOMetrics(map[string]string{
		"read_bytes":            "nope",
		"write_bytes":           "",
		"cancelled_write_bytes": "oops",
	})

	if metrics.readBytes != 0 || metrics.writeBytes != 0 || metrics.cancelledWriteBytes != 0 {
		t.Fatalf("metrics = %+v, want zeroed values", metrics)
	}
}
