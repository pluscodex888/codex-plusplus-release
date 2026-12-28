package main

import (
	"context"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"answergata/internal/answerclient"
	"answergata/internal/bridgecrypto"
	"answergata/internal/config"
	"answergata/internal/dohresolver"
	"answergata/internal/linuxvmrelay"
	"answergata/internal/relayclient"
	"answergata/internal/server"
	"answergata/internal/store"
	"answergata/internal/terminalgateway"
)

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	slog.SetDefault(logger)
	cfg, err := config.Load()
	if err != nil {
		logger.Error("invalid configuration", "error", err)
		os.Exit(2)
	}
	var keyBytes []byte
	if cfg.ServerPrivateKeyConfigured {
		keyBytes = cfg.ServerPrivateKey[:]
	}
	key, err := bridgecrypto.ParseX25519PrivateKey(keyBytes)
	if !cfg.ServerPrivateKeyConfigured {
		key, err = bridgecrypto.GenerateX25519Key()
		logger.Warn("using ephemeral X25519 key; existing sessions will not survive restart")
	}
	if err != nil {
		logger.Error("server key initialization failed", "error", err)
		os.Exit(2)
	}
	var stateStore store.Store = store.NewMemory()
	if cfg.RedisAddress != "" {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		redisStore, redisErr := store.NewRedis(ctx, cfg.RedisAddress, cfg.RedisPassword, cfg.RedisDB, cfg.SessionStoreKey)
		cancel()
		if redisErr != nil {
			logger.Error("redis initialization failed", "error", redisErr)
			os.Exit(2)
		}
		defer redisStore.Close()
		stateStore = redisStore
		logger.Info("redis store enabled", "address", cfg.RedisAddress, "db", cfg.RedisDB)
	}
	var terminalGateway terminalgateway.Gateway
	if cfg.TerminalControlEnabled {
		gateway, gatewayErr := terminalgateway.New(context.Background(), cfg)
		if gatewayErr != nil {
			logger.Error("terminal-control tunnel unavailable; legacy bridge remains active", "error", gatewayErr)
		} else {
			terminalGateway = gateway
			defer terminalGateway.Close()
		}
	}
	var linuxVMRelay *linuxvmrelay.Relay
	if cfg.LinuxVMRelayEnabled {
		linuxVMRelay, err = linuxvmrelay.New(linuxvmrelay.Config{
			PublicPath:       cfg.LinuxVMRelayPath,
			NodeTokens:       cfg.LinuxVMRelayNodeTokens,
			InternalHMAC:     cfg.LinuxVMRelayInternalHMAC,
			MaxBody:          cfg.LinuxVMRelayMaxBody,
			RequestTimeout:   cfg.LinuxVMRelayRequestTimeout,
			HeartbeatTimeout: cfg.LinuxVMRelayHeartbeatTimeout,
		})
		if err != nil {
			logger.Error("LinuxVM relay initialization failed", "error", err)
			os.Exit(2)
		}
	}
	handler := server.NewWithTerminalGateway(
		cfg,
		stateStore,
		answerclient.New(cfg.AnswerBaseURL, cfg.AnswerSecret, cfg.AnswerLegacyExchange),
		relayclient.New(),
		key,
		logger,
		terminalGateway,
	).WithLinuxVMRelay(linuxVMRelay).Handler()
	httpServer := &http.Server{Addr: cfg.ListenAddress, Handler: handler, ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 90 * time.Second}
	go func() {
		logger.Info("answergata listening", "address", cfg.ListenAddress, "public_dns_resolver", dohresolver.Provider)
		if err := httpServer.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			logger.Error("server stopped", "error", err)
			os.Exit(1)
		}
	}()
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGINT, syscall.SIGTERM)
	<-stop
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := httpServer.Shutdown(ctx); err != nil {
		logger.Error("graceful shutdown failed", "error", err)
	}
}
