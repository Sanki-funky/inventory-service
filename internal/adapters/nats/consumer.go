// Package nats is the NATS JetStream adapter: the connection, and the
// consumer that reads sales.completed events and has them deducted from the
// stock.
package nats

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"

	"github.com/Sanki-funky/inventory-service/internal/adapters/events"
	"github.com/Sanki-funky/inventory-service/internal/domain"
	"github.com/Sanki-funky/inventory-service/internal/usecase"
)

// The stream sales-service publishes its events to. Whichever service starts
// first creates it, with the same settings.
const (
	StreamName     = "SALES"
	StreamSubjects = "sales.>"
)

// ConsumerName is inventory's durable consumer on the SALES stream.
// JetStream remembers which events it has acknowledged, so inventory picks
// up where it left off after a restart or an outage.
const ConsumerName = "inventory"

const (
	// ackWait is how long JetStream waits for an answer before it delivers a
	// message again. handleTimeout stays below it, so a slow message is
	// answered before it's redelivered.
	ackWait       = 30 * time.Second
	handleTimeout = 20 * time.Second
	// setupRetry is how often Run tries again while NATS isn't reachable.
	setupRetry = 5 * time.Second
)

// Connect connects to NATS. Like the database pool, it doesn't wait for the
// server: if NATS is down, it keeps trying in the background, and the
// service still starts and serves GET /stock. Sales wait in the stream.
func Connect(url string, logger *slog.Logger) (*nats.Conn, error) {
	return nats.Connect(url,
		nats.Name("inventory-service"),
		nats.RetryOnFailedConnect(true),
		nats.MaxReconnects(-1),
		nats.ReconnectWait(2*time.Second),
		nats.ConnectHandler(func(*nats.Conn) { logger.Info("connected to NATS") }),
		nats.ReconnectHandler(func(*nats.Conn) { logger.Info("reconnected to NATS") }),
		nats.DisconnectErrHandler(func(_ *nats.Conn, err error) {
			if err != nil {
				logger.Warn("disconnected from NATS", slog.Any("error", err))
			}
		}),
	)
}

// SaleApplier deducts one sale from the stock. usecase.Sales implements it.
type SaleApplier interface {
	Apply(ctx context.Context, sale domain.SaleCompleted) (usecase.ApplyResult, error)
}

// SalesConsumer reads sales.completed events from JetStream and applies them.
type SalesConsumer struct {
	js     jetstream.JetStream
	sales  SaleApplier
	logger *slog.Logger
}

func NewSalesConsumer(nc *nats.Conn, sales SaleApplier, logger *slog.Logger) (*SalesConsumer, error) {
	js, err := jetstream.New(nc)
	if err != nil {
		return nil, fmt.Errorf("jetstream: %w", err)
	}
	return &SalesConsumer{js: js, sales: sales, logger: logger}, nil
}

// Run consumes events until ctx is cancelled. While NATS is down it keeps
// trying to start. On shutdown it finishes the message in hand, and messages
// it hasn't answered are delivered again after the next start.
func (c *SalesConsumer) Run(ctx context.Context) {
	for {
		consuming, err := c.start(ctx)
		if err == nil {
			c.logger.Info("consuming sales events",
				slog.String("stream", StreamName), slog.String("consumer", ConsumerName))
			select {
			case <-ctx.Done():
				consuming.Stop()
				<-consuming.Closed()
				return
			case <-consuming.Closed():
				// Such as the consumer being deleted on the server.
				err = errors.New("consuming stopped")
			}
		}
		if ctx.Err() != nil {
			return
		}
		c.logger.Warn("can't consume sales events yet, retrying",
			slog.Any("error", err), slog.String("in", setupRetry.String()))
		select {
		case <-ctx.Done():
			return
		case <-time.After(setupRetry):
		}
	}
}

// start makes sure the stream and the durable consumer exist, then starts
// receiving messages.
func (c *SalesConsumer) start(ctx context.Context) (jetstream.ConsumeContext, error) {
	setupCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := c.ensureStream(setupCtx); err != nil {
		return nil, err
	}
	consumer, err := c.js.CreateOrUpdateConsumer(setupCtx, StreamName, jetstream.ConsumerConfig{
		Durable:       ConsumerName,
		Description:   "inventory-service deducts the ingredients of each sale",
		FilterSubject: domain.SaleCompletedSubject,
		// Every event still in the stream, the first time the consumer is
		// created. After that JetStream continues from the last acknowledged.
		DeliverPolicy: jetstream.DeliverAllPolicy,
		AckPolicy:     jetstream.AckExplicitPolicy,
		AckWait:       ackWait,
		// Never give up on a sale by itself: handle decides when to drop one.
		MaxDeliver:    -1,
		MaxAckPending: 100,
	})
	if err != nil {
		return nil, fmt.Errorf("consumer %s: %w", ConsumerName, err)
	}
	return consumer.Consume(
		func(msg jetstream.Msg) { c.handle(ctx, msg) },
		jetstream.PullMaxMessages(10),
		jetstream.ConsumeErrHandler(func(_ jetstream.ConsumeContext, err error) {
			c.logger.Warn("receiving sales events", slog.Any("error", err))
		}),
	)
}

// ensureStream creates the SALES stream if sales-service hasn't yet, with
// the same settings it uses. An existing stream is left as it is.
func (c *SalesConsumer) ensureStream(ctx context.Context) error {
	_, err := c.js.Stream(ctx, StreamName)
	if errors.Is(err, jetstream.ErrStreamNotFound) {
		_, err = c.js.CreateStream(ctx, jetstream.StreamConfig{
			Name:     StreamName,
			Subjects: []string{StreamSubjects},
			Storage:  jetstream.FileStorage,
			MaxAge:   30 * 24 * time.Hour,
		})
		if errors.Is(err, jetstream.ErrStreamNameAlreadyInUse) {
			err = nil // sales created it at the same moment
		}
	}
	if err != nil {
		return fmt.Errorf("stream %s: %w", StreamName, err)
	}
	return nil
}

// handle processes one message and answers JetStream.
func (c *SalesConsumer) handle(runCtx context.Context, msg jetstream.Msg) {
	// A shutdown doesn't cancel the message in hand: it finishes, so the
	// database transaction isn't cut off halfway.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(runCtx), handleTimeout)
	defer cancel()

	delivered := uint64(1)
	if meta, err := msg.Metadata(); err == nil {
		delivered = meta.NumDelivered
	}
	out := c.process(ctx, msg.Data(), delivered)

	var err error
	switch out.action {
	case ack:
		err = msg.Ack()
	case retry:
		err = msg.NakWithDelay(out.delay)
	case drop:
		err = msg.TermWithReason(out.reason)
	}
	if err != nil {
		c.logger.Warn("answering JetStream failed; the message will be delivered again",
			slog.String("subject", msg.Subject()), slog.Any("error", err))
	}
}

type action int

const (
	ack   action = iota // done: applied, or a duplicate
	retry               // try again after delay
	drop                // can never succeed: don't deliver again
)

type outcome struct {
	action action
	delay  time.Duration
	reason string
}

// process decodes and applies one event and decides the answer. It has no
// JetStream types, so it's tested without a NATS server.
func (c *SalesConsumer) process(ctx context.Context, data []byte, delivered uint64) outcome {
	sale, err := events.DecodeSaleCompleted(data)
	if err != nil {
		c.logger.Error("dropping a sales.completed message that can't be read", slog.Any("error", err))
		return outcome{action: drop, reason: err.Error()}
	}
	attrs := []any{
		slog.String("event_id", sale.EventID.String()),
		slog.String("sale_id", sale.SaleID.String()),
		slog.String("tenant_id", sale.TenantID.String()),
		slog.String("location_id", sale.LocationID.String()),
		slog.Uint64("delivery", delivered),
	}

	result, err := c.sales.Apply(ctx, sale)
	var invalid *domain.ValidationError
	switch {
	case err == nil:
		c.logger.Info("sale "+string(result), attrs...)
		return outcome{action: ack}
	case errors.As(err, &invalid), errors.Is(err, usecase.ErrRecipeNotFound):
		c.logger.Error("dropping a sale that can't be deducted", append(attrs, slog.Any("error", err))...)
		return outcome{action: drop, reason: err.Error()}
	default:
		// Catalog or the database is unavailable, or something unexpected.
		// The sale stays in the stream and is tried again later.
		delay := retryDelay(delivered)
		c.logger.Warn("can't apply the sale yet, retrying",
			append(attrs, slog.Any("error", err), slog.String("in", delay.String()))...)
		return outcome{action: retry, delay: delay}
	}
}

// retryDelay waits longer after each failed delivery: 2s, 4s, 8s, ... up to
// a minute, so an outage isn't hammered with retries.
func retryDelay(delivered uint64) time.Duration {
	const first, limit = 2 * time.Second, time.Minute
	delay := first
	for i := uint64(1); i < delivered && delay < limit; i++ {
		delay *= 2
	}
	return min(delay, limit)
}
