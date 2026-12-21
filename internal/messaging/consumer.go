package messaging

import (
	"context"
	"encoding/json"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"
	"go.uber.org/zap"

	"github.com/april/shorten-link/internal/metrics"
	"github.com/april/shorten-link/internal/service"
)

const (
	batchSize  = 500
	flushEvery = 2 * time.Second
)

type ClickConsumer struct {
	ch   *amqp.Channel
	repo service.LinkRepository
	log  *zap.Logger
}

func NewClickConsumer(ch *amqp.Channel, repo service.LinkRepository, log *zap.Logger) *ClickConsumer {
	return &ClickConsumer{ch: ch, repo: repo, log: log}
}

func (c *ClickConsumer) Start(ctx context.Context) error {
	if err := c.ch.Qos(batchSize, 0, false); err != nil {
		return err
	}

	msgs, err := c.ch.Consume(QueueClicks, "click-consumer", false, false, false, false, nil)
	if err != nil {
		return err
	}

	batch := newClickBatch()
	timer := time.NewTimer(flushEvery)
	defer timer.Stop()

	flush := func() {
		batch.flush(context.Background(), c.repo, c.log)
		if !timer.Stop() {
			select {
			case <-timer.C:
			default:
			}
		}
		timer.Reset(flushEvery)
	}

	for {
		select {
		case d, ok := <-msgs:
			if !ok {
				flush()
				return nil
			}
			var evt struct {
				Code string `json:"code"`
			}
			if err := json.Unmarshal(d.Body, &evt); err != nil || evt.Code == "" {
				c.log.Warn("invalid click event, discarding", zap.ByteString("body", d.Body))
				nack(c.log, d, false)
				metrics.WorkerMessage(QueueClicks, "dlq", 1)
				continue
			}
			batch.add(d, evt.Code)
			if len(batch.pending) >= batchSize {
				flush()
			}

		case <-timer.C:
			flush()

		case <-ctx.Done():
			flush()
			return nil
		}
	}
}

type clickBatch struct {
	counts  map[string]int64
	pending []amqp.Delivery
}

func newClickBatch() *clickBatch {
	return &clickBatch{counts: make(map[string]int64, batchSize), pending: make([]amqp.Delivery, 0, batchSize)}
}

func (b *clickBatch) add(d amqp.Delivery, code string) {
	b.counts[code]++
	b.pending = append(b.pending, d)
}

func (b *clickBatch) flush(ctx context.Context, repo service.LinkRepository, log *zap.Logger) {
	if len(b.counts) == 0 {
		return
	}
	start := time.Now()
	err := repo.BatchUpdateClicks(ctx, b.counts)
	flushDur := time.Since(start)
	metrics.ClickFlush(len(b.pending), flushDur, err == nil)
	if err != nil {
		log.Error("batch update clicks", zap.Error(err), zap.Strings("request_ids", b.requestIDs()))
		for _, d := range b.pending {
			nack(log, d, !d.Redelivered)
			metrics.WorkerMessage(QueueClicks, nackResult(d), 1)
		}
	} else {
		for _, d := range b.pending {
			ack(log, d)
		}
		metrics.WorkerMessage(QueueClicks, "ack", len(b.pending))
	}
	b.counts = make(map[string]int64, batchSize)
	b.pending = b.pending[:0]
}

func (b *clickBatch) requestIDs() []string {
	var ids []string
	for _, d := range b.pending {
		if id := requestIDOf(d); id != "" && len(ids) < batchSize {
			ids = append(ids, id)
		}
	}
	return ids
}

func ack(log *zap.Logger, d amqp.Delivery) {
	if err := d.Ack(false); err != nil {
		log.Warn("ack failed", zap.String("routing_key", d.RoutingKey), zap.Error(err))
	}
}

func nack(log *zap.Logger, d amqp.Delivery, requeue bool) {
	if err := d.Nack(false, requeue); err != nil {
		log.Warn("nack failed", zap.String("routing_key", d.RoutingKey), zap.Bool("requeue", requeue), zap.Error(err))
	}
}

func nackResult(d amqp.Delivery) string {
	if d.Redelivered {
		return "dlq"
	}
	return "nack"
}

type DLQConsumer struct {
	ch    *amqp.Channel
	queue string
	log   *zap.Logger
}

func NewDLQConsumer(ch *amqp.Channel, queue string, log *zap.Logger) *DLQConsumer {
	return &DLQConsumer{ch: ch, queue: queue, log: log}
}

func (c *DLQConsumer) Start(ctx context.Context) error {
	msgs, err := c.ch.Consume(c.queue, c.queue+"-consumer", false, false, false, false, nil)
	if err != nil {
		return err
	}

	for {
		select {
		case d, ok := <-msgs:
			if !ok {
				return nil
			}
			c.handle(d)
		case <-ctx.Done():
			return nil
		}
	}
}

func (c *DLQConsumer) handle(d amqp.Delivery) {
	c.log.Error("dead-letter message received — manual inspection required",
		zap.ByteString("body", d.Body),
		zap.String("routing_key", d.RoutingKey),
		ridField(requestIDOf(d)),
	)
	ack(c.log, d)
}
