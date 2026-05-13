package gates

import (
	"fmt"
	"strings"
)

const (
	forbiddenPacketCorruptStream0      = "Packet corrupt (stream = 0"
	forbiddenCorruptInputPacketStream0 = "corrupt input packet in stream 0"
)

func ForbiddenCorruptInputSignatures() []string {
	return []string{
		forbiddenPacketCorruptStream0,
		forbiddenCorruptInputPacketStream0,
	}
}

func FindForbiddenCorruptInputMatches(stderr string) []string {
	if stderr == "" {
		return nil
	}

	var matches []string
	for _, sig := range ForbiddenCorruptInputSignatures() {
		if sig == "" {
			continue
		}
		if strings.Contains(stderr, sig) {
			matches = append(matches, sig)
		}
	}
	return matches
}

func EnforceNoCorruptInputSignatures(stderr string) error {
	matches := FindForbiddenCorruptInputMatches(stderr)
	if len(matches) == 0 {
		return nil
	}
	return fmt.Errorf("forbidden corrupt-input signatures matched=%v", matches)
}
