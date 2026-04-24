package streamstate

import "github.com/asticode/go-astiav"

type VideoParamSetMask uint8

const (
	VideoParamVPS VideoParamSetMask = 1
	VideoParamSPS VideoParamSetMask = 2
	VideoParamPPS VideoParamSetMask = 4
)

func RequiredVideoParamSets(codecID astiav.CodecID) VideoParamSetMask {
	switch codecID {
	case astiav.CodecIDHevc:
		return VideoParamVPS | VideoParamSPS | VideoParamPPS
	case astiav.CodecIDH264:
		return VideoParamSPS | VideoParamPPS
	default:
		return 0
	}
}

func (s *StreamState) ResetVideoParamSetState(codecID astiav.CodecID) {
	if s == nil {
		return
	}
	s.RequiredVideoParamSets = RequiredVideoParamSets(codecID)
	s.ObservedVideoParamSets = 0
}

func (s *StreamState) MarkObservedVideoParamSetsFromNALUs(codecID astiav.CodecID, nalus [][]byte) {
	if s == nil || len(nalus) == 0 {
		return
	}

	required := RequiredVideoParamSets(codecID)
	if s.RequiredVideoParamSets != required {
		s.RequiredVideoParamSets = required
		s.ObservedVideoParamSets = 0
	}
	if required == 0 {
		return
	}

	observed := VideoParamSetMask(0)
	for _, n := range nalus {
		if len(n) == 0 {
			continue
		}
		switch codecID {
		case astiav.CodecIDHevc:
			switch (n[0] >> 1) & 0x3F {
			case 32:
				observed |= VideoParamVPS
			case 33:
				observed |= VideoParamSPS
			case 34:
				observed |= VideoParamPPS
			}
		case astiav.CodecIDH264:
			switch n[0] & 0x1F {
			case 7:
				observed |= VideoParamSPS
			case 8:
				observed |= VideoParamPPS
			}
		}
	}

	s.ObservedVideoParamSets |= observed
}

func (s *StreamState) HasCompleteVideoParamSets(codecID astiav.CodecID) bool {
	if s == nil {
		return false
	}

	required := RequiredVideoParamSets(codecID)
	if required == 0 {
		return true
	}
	if s.RequiredVideoParamSets != required {
		return false
	}
	return s.ObservedVideoParamSets&required == required
}
