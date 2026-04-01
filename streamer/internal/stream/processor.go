package stream

import (
	"videostream/internal/config"
)

// Run initializes the stream factory and starts all configured streams.
func Run(cfg *config.Config) error {
	done := make(chan struct{})

	handlers := []StreamHandler{
		&DefaultHandler{},
		&RTSPHandler{},
	}

	factory, err := NewStreamFactory(cfg, done, handlers)
	if err != nil {
		return err
	}

	startRuntimeDiagnostics(done, factory)
	go factory.StartAll(cfg)
	return nil
}
