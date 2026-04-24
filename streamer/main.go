package main

import (
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"videostream/internal/api"
	"videostream/internal/apihelper"
	"videostream/internal/archivestorage"
	"videostream/internal/config"
	"videostream/internal/hlsarchive"
	"videostream/internal/hlswriter"
	"videostream/internal/logging"
	"videostream/internal/offload"
	"videostream/internal/stream"
	"videostream/internal/streamio"
)

func main() {
	cfg, err := config.Load("config.toml")
	if err != nil {
		logging.Fatalf("failed to load config: %v", err)
	}
	if err := logging.SetLevelFromString(cfg.LogLevel); err != nil {
		logging.Fatalf("invalid log level %q: %v", cfg.LogLevel, err)
	}
	streamio.SetDefaultRTSPReadTimeout(cfg.RTSPReadTimeout())
	if err := logging.InitSentry(logging.SentryOptions{
		DSN:                cfg.SentryDSN,
		Environment:        cfg.SentryEnv,
		Release:            cfg.SentryRelease,
		ServerName:         cfg.SentryServerName,
		MinLevel:           cfg.SentryMinLevel,
		EnableTracing:      cfg.SentryEnableTracing,
		TracesSampleRate:   cfg.SentryTracesSampleRate,
		ProfilesSampleRate: cfg.SentryProfilesSampleRate,
	}); err != nil {
		logging.Errorf("sentry disabled: %v", err)
	}
	defer logging.Shutdown()
	if err := apihelper.InitConfigManager("config.toml", cfg); err != nil {
		logging.Fatalf("failed to init config manager: %v", err)
	}
	remotes, err := archivestorage.BuildWritableRemotesFromConfig(cfg.StorageBackends)
	if err != nil {
		logging.Fatalf("failed to build configured writable backends: %v", err)
	}
	resolver := archivestorage.NewWritableResolver(archivestorage.NewLocalBackend(), remotes...)
	dispatcher, err := offload.NewDispatcher(remotes, offload.DispatcherOptions{
		WorkerCount:        cfg.OffloadWorkers,
		SweepInterval:      time.Duration(cfg.OffloadSweepIntervalMin) * time.Minute,
		LeaseTTL:           time.Duration(cfg.OffloadLeaseTimeoutMin) * time.Minute,
		BackendConcurrency: offload.BackendConcurrencyFromStorageBackends(cfg.StorageBackends),
	})
	if err != nil {
		logging.Fatalf("failed to initialize offload dispatcher: %v", err)
	}
	dispatcher.RegisterStreams(cfg.Streams)
	if err := dispatcher.Start(); err != nil {
		logging.Fatalf("failed to start offload dispatcher: %v", err)
	}
	api.SetOffloadDispatcher(dispatcher)
	hlswriter.SetOffloadSegmentEventHook(func(event hlswriter.OffloadSegmentEnqueuedEvent) {
		dispatcher.NotifySegmentEnqueued(offload.SegmentEnqueuedEvent{
			StreamUID:     event.StreamUID,
			OutputDir:     event.OutputDir,
			SegmentID:     event.SegmentID,
			TargetBackend: event.TargetBackend,
		})
	})
	archivestorage.SetDefaultResolver(resolver)
	hlsarchive.SetStorageResolver(resolver)
	if err := stream.Run(cfg); err != nil {
		logging.Fatalf("run failed: %v", err)
	}

	api.InitArchiveManager()
	api.InitCameraScanManager()
	apiType := strings.ToLower(cfg.APIType)
	switch apiType {
	case "tcp":
		if err := api.StartRESTTCPAPI(cfg.APIListenAddr); err != nil {
			logging.Fatalf("failed to start tcp api: %v", err)
		}
		logging.Infof("server started. management via TCP: %s", cfg.APIListenAddr)
	default:
		if err := api.StartRESTUnixAPI(cfg.APIUnixSocket); err != nil {
			logging.Fatalf("failed to start unix api: %v", err)
		}
		logging.Infof("server started. management via unix socket: %s", cfg.APIUnixSocket)
	}

	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
	logging.RegisterReloadSignal(sig)

	for {
		s := <-sig
		if logging.IsReloadSignal(s) {
			if err := logging.ReopenStandardLogFiles(); err != nil {
				logging.Errorf("failed to reopen log files on reload signal: %v", err)
			} else {
				logging.Infof("log files reopened on reload signal")
			}
			continue
		}

		logging.Infof("shutdown signal received")
		api.ShutdownArchiveManager()
		api.ShutdownCameraScanManager()
		api.ShutdownRESTAPI(2 * time.Second)
		if stream.GlobalFactory != nil {
			stream.GlobalFactory.Shutdown()
		}
		hlswriter.ResetOffloadSegmentEventHook()
		api.SetOffloadDispatcher(nil)
		if err := dispatcher.Stop(60 * time.Second); err != nil {
			logging.Warnf("offload dispatcher drain timeout reached; continuing shutdown: %v", err)
		} else {
			logging.Infof("offload dispatcher drained in-flight workers before shutdown")
		}
		logging.Infof("shutdown server complete")
		return
	}
}
