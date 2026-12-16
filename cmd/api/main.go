// Command api is the inventory-service binary. It reads the configuration and
// sets up JSON logging, then:
//
//	inventory-service          serves HTTP until it receives SIGINT or SIGTERM
//	inventory-service migrate  applies the database migrations and exits
package main

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"sync"
	"syscall"

	"github.com/Sanki-funky/inventory-service/internal/adapters/catalog"
	natsadapter "github.com/Sanki-funky/inventory-service/internal/adapters/nats"
	"github.com/Sanki-funky/inventory-service/internal/adapters/postgres"
	"github.com/Sanki-funky/inventory-service/internal/config"
	"github.com/Sanki-funky/inventory-service/internal/usecase"
	"github.com/Sanki-funky/inventory-service/internal/web/httpapi"
	"github.com/Sanki-funky/inventory-service/migrations"
)

const serviceName = "inventory-service"

func main() {
	cfg, err := config.Load()
	if err != nil {
		newLogger(slog.LevelInfo).Error("invalid configuration", slog.Any("error", err))
		os.Exit(1)
	}
	logger := newLogger(cfg.LogLevel)
	slog.SetDefault(logger)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	// After the first signal, restore default signal handling, so a second
	// Ctrl+C or SIGTERM stops the process immediately instead of waiting for
	// the graceful shutdown.
	context.AfterFunc(ctx, stop)

	if err := run(ctx, os.Args[1:], cfg, logger); err != nil {
		logger.Error("service stopped with an error", slog.Any("error", err))
		os.Exit(1)
	}
}

// run picks what the binary does from its arguments.
func run(ctx context.Context, args []string, cfg config.Config, logger *slog.Logger) error {
	switch {
	case len(args) == 0:
		return serve(ctx, cfg, logger)
	case len(args) == 1 && args[0] == "migrate":
		// Kubernetes runs this as an initContainer before the API starts.
		return postgres.Migrate(ctx, cfg.DatabaseURL, migrations.FS, logger)
	default:
		return fmt.Errorf("unknown arguments %q: run with no arguments to serve the API, or with \"migrate\"", args)
	}
}

func newLogger(level slog.Level) *slog.Logger {
	handler := slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: level})
	return slog.New(handler).With(slog.String("service", serviceName))
}

// serve wires the service together, consumes sales events and serves HTTP.
// Each dependency is created here, and its health is added to the readiness
// checks.
func serve(ctx context.Context, cfg config.Config, logger *slog.Logger) error {
	pool, err := postgres.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer pool.Close()
	db := pool.Config().ConnConfig
	logger.Info("database configured", slog.String("host", db.Host), slog.String("database", db.Database))

	stock := usecase.NewStock(postgres.NewStockRepository(pool))

	// Each sale's ingredients come from its recipe in catalog, over gRPC when
	// CATALOG_GRPC_ADDR is set, otherwise over REST. The use case doesn't
	// know which: both clients implement usecase.Catalog.
	var catalogClient usecase.Catalog
	if cfg.CatalogGRPCAddr != "" {
		grpcClient, err := catalog.NewGRPCClient(cfg.CatalogGRPCAddr, cfg.CatalogTimeout)
		if err != nil {
			return err
		}
		defer grpcClient.Close()
		catalogClient = grpcClient
		logger.Info("catalog configured", slog.String("transport", "grpc"),
			slog.String("address", cfg.CatalogGRPCAddr), slog.String("timeout", cfg.CatalogTimeout.String()))
	} else {
		catalogClient = catalog.NewClient(cfg.CatalogURL, cfg.CatalogTimeout)
		logger.Info("catalog configured", slog.String("transport", "rest"),
			slog.String("url", cfg.CatalogURL), slog.String("timeout", cfg.CatalogTimeout.String()))
	}
	sales := usecase.NewSales(postgres.NewSaleRepository(pool), catalogClient)

	// NATS and catalog aren't readiness checks on purpose: while either is
	// down, GET /stock still works, and sales wait in the stream until the
	// consumer can apply them.
	nc, err := natsadapter.Connect(cfg.NATSURL, logger)
	if err != nil {
		return fmt.Errorf("nats: %w", err)
	}
	defer nc.Close()
	consumer, err := natsadapter.NewSalesConsumer(nc, sales, logger)
	if err != nil {
		return err
	}

	readiness := httpapi.NewReadiness(httpapi.Check{Name: "database", Run: pool.Ping})
	metrics := httpapi.NewMetrics()
	router := httpapi.NewRouter(logger, readiness, metrics, stock)
	server := httpapi.NewServer(router, logger)

	listener, err := net.Listen("tcp", fmt.Sprintf(":%d", cfg.Port))
	if err != nil {
		return err
	}

	// The consumer runs next to the HTTP server and stops after it, before
	// the NATS connection and the database pool close.
	consumerCtx, stopConsumer := context.WithCancel(ctx)
	var consumerDone sync.WaitGroup
	consumerDone.Go(func() { consumer.Run(consumerCtx) })
	defer func() {
		stopConsumer()
		consumerDone.Wait()
	}()

	return httpapi.Serve(ctx, server, listener, readiness, cfg.ShutdownTimeout, logger)
}
