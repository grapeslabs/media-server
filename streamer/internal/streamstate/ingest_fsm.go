package streamstate

type IngestReadiness uint8

const (
	IngestNotReady IngestReadiness = iota
	IngestWaitBoundary
	IngestReady
)

func (s *StreamState) SetIngestNotReady(reason string) {
	_ = reason
	if s == nil {
		return
	}
	s.IngestReadiness = IngestNotReady
}

func (s *StreamState) AdvanceIngestReadinessOnVideoPacket(isIndependentBoundary bool) {
	if s == nil {
		return
	}
	if s.IngestReadiness == IngestReady {
		return
	}
	if s.IngestReadiness == IngestNotReady {
		s.IngestReadiness = IngestWaitBoundary
	}
	if isIndependentBoundary {
		s.IngestReadiness = IngestReady
	}
}

func (s *StreamState) IsIngestReady() bool {
	return s != nil && s.IngestReadiness == IngestReady
}
