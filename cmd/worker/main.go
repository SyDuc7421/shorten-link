package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"go.uber.org/zap"

	"github.com/april/shorten-link/config"
	"github.com/april/shorten-link/internal/logger"
	"github.com/april/shorten-link/internal/messaging"
	"github.com/april/shorten-link/internal/metrics"
	"github.com/april/shorten-link/internal/repository"
	"github.com/april/shorten-link/internal/service"
)

func main() {
	cfg, err := config.Load()
	if err != nil {
		fmt.Fprintf(os.Stderr, "failed to load config: %v\n", err)
		os.Exit(1)
	}

	log, err := logger.New()
	if err != nil {
		fmt.Fprintf(os.Stderr, "failed to initialize logger: %v\n", err)
		os.Exit(1)
	}
	defer func() { _ = log.Sync() }()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	metricsStopped, err := metrics.Serve(ctx, cfg.MetricsPort, log)
	if err != nil {
		log.Fatal("failed to start metrics listener", zap.Error(err))
	}

	db, err := cfg.OpenMySQL(ctx)
	if err != nil {
		log.Fatal("failed to connect MySQL", zap.Error(err))
	}
	defer db.Close()
	log.Info("MySQL connected")

	mqConn, err := cfg.DialRabbitMQ()
	if err != nil {
		log.Fatal("failed to connect RabbitMQ", zap.Error(err))
	}
	defer mqConn.Close()
	log.Info("RabbitMQ connected")

	if err := messaging.Setup(mqConn); err != nil {
		log.Fatal("failed to setup messaging", zap.Error(err))
	}

	repo := repository.NewLinkMySQL(db)

	clickCh, err := mqConn.Channel()
	if err != nil {
		log.Fatal("failed to open click consumer channel", zap.Error(err))
	}
	defer clickCh.Close()

	dlqCh, err := mqConn.Channel()
	if err != nil {
		log.Fatal("failed to open DLQ consumer channel", zap.Error(err))
	}
	defer dlqCh.Close()

	clickConsumer := messaging.NewClickConsumer(clickCh, repo, log)
	dlqConsumer := messaging.NewDLQConsumer(dlqCh, messaging.QueueDLQ, log)

	notifCh, err := mqConn.Channel()
	if err != nil {
		log.Fatal("failed to open notification consumer channel", zap.Error(err))
	}
	defer notifCh.Close()

	notifDLQCh, err := mqConn.Channel()
	if err != nil {
		log.Fatal("failed to open notification DLQ consumer channel", zap.Error(err))
	}
	defer notifDLQCh.Close()

	notifConsumer := messaging.NewNotificationConsumer(notifCh, repository.NewNotificationMySQL(db), log)
	notifDLQConsumer := messaging.NewDLQConsumer(notifDLQCh, messaging.QueueNotificationsDLQ, log)

	pub := messaging.NewPublisher(cfg.DialRabbitMQ, log)
	defer pub.Close()
	metrics.RegisterPublisherConnected(pub.Connected)
	scanner := service.NewExpiryScanner(repository.NewNotificationMySQL(db), pub, log)

	errc := make(chan error, 5)

	go func() {
		log.Info("click consumer started")
		errc <- clickConsumer.Start(ctx)
	}()

	go func() {
		log.Info("DLQ consumer started")
		errc <- dlqConsumer.Start(ctx)
	}()

	go func() {
		log.Info("notification consumer started")
		errc <- notifConsumer.Start(ctx)
	}()

	go func() {
		log.Info("notification DLQ consumer started")
		errc <- notifDLQConsumer.Start(ctx)
	}()

	go func() {
		log.Info("expiry scanner started", zap.Duration("interval", cfg.ExpiryScanInterval))
		errc <- scanner.Run(ctx, cfg.ExpiryScanInterval)
	}()

	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)

	failed := waitForShutdown(log, quit, errc, cancel, 5)
	<-metricsStopped
	if failed {
		log.Error("worker stopped after consumer failure")
		_ = log.Sync()
		os.Exit(1)
	}
	log.Info("worker stopped")
}

func waitForShutdown(log *zap.Logger, quit <-chan os.Signal, errc <-chan error, cancel context.CancelFunc, n int) (failed bool) {
	remaining := n
	select {
	case sig := <-quit:
		log.Info("signal received, shutting down", zap.String("signal", sig.String()))
		cancel()
	case err := <-errc:
		log.Error("consumer exited", zap.Error(err))
		remaining--
		failed = true
		cancel()
	}

	for i := 0; i < remaining; i++ {
		if err := <-errc; err != nil {
			log.Error("consumer shutdown error", zap.Error(err))
		}
	}
	return failed
}
