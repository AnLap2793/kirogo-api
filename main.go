// Package main provides the entry point for Kiro API Proxy.
//
// Kiro API Proxy is a reverse proxy service that translates Kiro API requests
// into OpenAI and Anthropic (Claude) compatible formats. Key features include:
//   - Multi-account pool with round-robin load balancing
//   - Automatic OAuth token refresh
//   - Streaming response support for real-time AI interactions
//   - Admin panel for account and configuration management
//
// The service exposes the following endpoints:
//   - /v1/messages - Claude API compatible endpoint
//   - /v1/chat/completions - OpenAI API compatible endpoint
//   - /admin - Web-based administration panel
package main

import (
	"context"
	"fmt"
	"kiro-go/config"
	"kiro-go/logger"
	"kiro-go/pool"
	"kiro-go/proxy"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"
)

// shutdownTimeout bounds how long http.Server.Shutdown waits for in-flight
// requests (including long-lived SSE streams) to drain before giving up.
const shutdownTimeout = 10 * time.Second

// handlerCloseTimeout bounds Handler.Close (flushing buffered usage records
// and stopping background goroutines) separately from shutdownTimeout. It
// must NOT share a context/budget with srv.Shutdown: an in-flight SSE stream
// can consume the entire shutdownTimeout on its own, and if Close then
// inherited an already-expired context it would return immediately without
// waiting for the drain, silently dropping buffered records (the exact
// failure graceful shutdown exists to prevent).
const handlerCloseTimeout = 5 * time.Second

func main() {
	// 配置文件路径，支持环境变量覆盖
	configPath := "data/config.json"
	if envPath := os.Getenv("CONFIG_PATH"); envPath != "" {
		configPath = envPath
	}

	// 确保数据目录存在
	if err := os.MkdirAll(filepath.Dir(configPath), 0755); err != nil {
		log.Fatalf("Failed to create data directory: %v", err)
	}

	// 加载配置
	if err := config.Init(configPath); err != nil {
		log.Fatalf("Failed to load config: %v", err)
	}

	// Initialize log level: LOG_LEVEL env var takes priority over config, defaulting to "info".
	logger.Init(config.GetLogLevel())

	// 环境变量覆盖密码
	if envPassword := os.Getenv("ADMIN_PASSWORD"); envPassword != "" {
		config.SetPassword(envPassword)
	}

	// 初始化账号池
	pool.GetPool()

	// 创建 HTTP 处理器（包含后台刷新任务）
	handler := proxy.NewHandler()

	// 启动服务器
	addr := fmt.Sprintf("%s:%d", config.GetHost(), config.GetPort())
	logger.Infof("Kiro-Go starting on http://%s (log level: %s)", addr, logger.LevelName(logger.GetLevel()))
	logger.Infof("Admin panel: http://%s/admin", addr)
	logger.Infof("Claude API: http://%s/v1/messages", addr)
	logger.Infof("OpenAI API: http://%s/v1/chat/completions", addr)

	// WriteTimeout intentionally 0: SSE streams can run for minutes while the
	// upstream model produces tokens. ReadHeaderTimeout + ReadTimeout still
	// guard against slowloris-style header/body stalls.
	srv := &http.Server{
		Addr:              addr,
		Handler:           handler,
		ReadHeaderTimeout: 30 * time.Second,
		ReadTimeout:       60 * time.Second,
		IdleTimeout:       120 * time.Second,
	}

	serverErr := make(chan error, 1)
	go func() {
		serverErr <- srv.ListenAndServe()
	}()

	// Graceful shutdown: on SIGINT/SIGTERM (e.g. `docker stop`, Ctrl+C), stop
	// accepting new connections, let in-flight requests finish, then flush
	// buffered usage records and stop background goroutines before exiting.
	// Without this, a mid-request SIGTERM would drop up to one flush
	// interval's worth of usage records and never persist anything at all
	// under a fast `restart: unless-stopped` cycle.
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM)

	select {
	case err := <-serverErr:
		if err != nil && err != http.ErrServerClosed {
			logger.Fatalf("Server failed: %v", err)
		}
	case sig := <-stop:
		logger.Infof("Received %s, shutting down gracefully (up to %s)...", sig, shutdownTimeout)

		// A second SIGINT/SIGTERM while shutdown is in progress forces an
		// immediate exit, so an operator is never stuck waiting out the full
		// drain window (or longer, if shutdown itself hangs) to terminate.
		go func() {
			sig2 := <-stop
			logger.Warnf("Received second %s during shutdown, forcing exit", sig2)
			os.Exit(1)
		}()

		shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
		defer cancel()
		if err := srv.Shutdown(shutdownCtx); err != nil {
			logger.Warnf("Server shutdown error: %v", err)
		}

		// handler.Close gets its own fresh timeout, created only after
		// srv.Shutdown returns. A long-lived SSE stream can consume the
		// entire shutdownTimeout on its own; reusing shutdownCtx here would
		// hand Close an already-expired context, making it return instantly
		// without waiting for the buffered usage-record drain.
		closeCtx, closeCancel := context.WithTimeout(context.Background(), handlerCloseTimeout)
		defer closeCancel()
		if err := handler.Close(closeCtx); err != nil {
			logger.Warnf("Handler close error: %v", err)
		}
		logger.Infof("Shutdown complete")
	}
}
