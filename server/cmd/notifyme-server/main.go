package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/redis/go-redis/v9"

	"notifyme-bot/server/internal/bot"
	"notifyme-bot/server/internal/config"
	"notifyme-bot/server/internal/httpapi"
	"notifyme-bot/server/internal/store"
	"notifyme-bot/server/internal/telegram"
)

func main() {
	logger := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))

	cfg, err := config.LoadFromEnv()
	if err != nil {
		logger.Error("configuration error", "error", err)
		os.Exit(1)
	}

	rdb := redis.NewClient(&redis.Options{
		Addr:     cfg.RedisAddr,
		Password: cfg.RedisPassword,
		DB:       cfg.RedisDB,
	})
	st := store.NewRedisStore(rdb, cfg.RedisKeyPrefix)
	defer st.Close()

	pingCtx, pingCancel := context.WithTimeout(context.Background(), 5*time.Second)
	if err := st.Ping(pingCtx); err != nil {
		logger.Warn("initial redis ping failed; server will continue and report degraded health until redis is reachable", "redis_addr", cfg.RedisAddr, "error", err)
	} else {
		logger.Info("connected to redis", "redis_addr", cfg.RedisAddr, "db", cfg.RedisDB)
	}
	pingCancel()

	tgClient := telegram.NewClient(cfg.TelegramBotToken)
	botHandler := bot.NewHandler(st, tgClient, cfg, logger)
	apiServer := httpapi.NewServer(st, tgClient, cfg, logger)

	httpSrv := &http.Server{
		Addr:              cfg.HTTPListenAddr,
		Handler:           apiServer.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	var wg sync.WaitGroup

	wg.Add(1)
	go func() {
		defer wg.Done()
		logger.Info("starting telegram bot poller")
		if err := botHandler.RunPolling(ctx); err != nil && !errors.Is(err, context.Canceled) {
			logger.Error("telegram poller stopped with error", "error", err)
		}
	}()

	wg.Add(1)
	go func() {
		defer wg.Done()
		logger.Info("starting HTTP notification server", "listen_addr", cfg.HTTPListenAddr, "public_url", cfg.PublicServerURL)
		if err := httpSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Error("HTTP server failed", "error", err)
			stop()
		}
	}()

	<-ctx.Done()
	logger.Info("shutdown signal received; draining servers")

	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer shutdownCancel()
	if err := httpSrv.Shutdown(shutdownCtx); err != nil {
		logger.Error("HTTP graceful shutdown error", "error", err)
	}

	wg.Wait()
	logger.Info("notifyme-server stopped")
}
