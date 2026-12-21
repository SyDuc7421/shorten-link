package messaging

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"
	"go.uber.org/zap"

	"github.com/april/shorten-link/internal/ctxkey"
	"github.com/april/shorten-link/internal/metrics"
)

var reconnectDelay = 2 * time.Second

type Publisher struct {
	mu   sync.Mutex
	dial func() (*amqp.Connection, error)
	conn *amqp.Connection
	ch   *amqp.Channel
	log  *zap.Logger

	reconnectDelay time.Duration

	connected atomic.Bool

	done      chan struct{}
	closeOnce sync.Once
}

func NewPublisher(dial func() (*amqp.Connection, error), log *zap.Logger) *Publisher {
	p := &Publisher{dial: dial, log: log, reconnectDelay: reconnectDelay, done: make(chan struct{})}
	if err := p.connect(); err != nil {
		log.Warn("rabbitmq unavailable, will retry", zap.Error(err))
	}
	go p.reconnectLoop()
	return p
}

func (p *Publisher) connect() error {
	conn, err := p.dial()
	if err != nil {
		return err
	}
	if err := Setup(conn); err != nil {
		conn.Close()
		return err
	}
	ch, err := conn.Channel()
	if err != nil {
		conn.Close()
		return err
	}
	p.mu.Lock()
	p.conn, p.ch = conn, ch
	p.mu.Unlock()
	p.connected.Store(true)
	return nil
}

func (p *Publisher) reconnectLoop() {
	for {
		p.mu.Lock()
		conn := p.conn
		p.mu.Unlock()

		if conn == nil || conn.IsClosed() {
			p.connected.Store(false)
		} else {
			closed := conn.NotifyClose(make(chan *amqp.Error, 1))
			select {
			case err := <-closed:
				p.connected.Store(false)
				p.log.Warn("rabbitmq connection lost", zap.Error(err))
			case <-p.done:
				return
			}
		}

		select {
		case <-time.After(p.reconnectDelay):
		case <-p.done:
			return
		}
		if err := p.connect(); err != nil {
			p.log.Warn("rabbitmq reconnect failed", zap.Error(err))
			continue
		}
		p.log.Info("rabbitmq reconnected")
	}
}

func (p *Publisher) IsClosed() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.conn == nil || p.conn.IsClosed()
}

func (p *Publisher) Connected() bool { return p.connected.Load() }

func (p *Publisher) openChannel() error {
	ch, err := p.conn.Channel()
	if err != nil {
		return fmt.Errorf("publisher: open channel: %w", err)
	}
	p.ch = ch
	return nil
}

const HeaderRequestID = "x-request-id"

func newPublishing(ctx context.Context, body []byte) amqp.Publishing {
	msg := amqp.Publishing{
		DeliveryMode: amqp.Persistent,
		ContentType:  "application/json",
		Timestamp:    time.Now(),
		Body:         body,
	}
	if id, ok := ctxkey.RequestID(ctx); ok {
		msg.Headers = amqp.Table{HeaderRequestID: id}
	}
	return msg
}

func requestIDOf(d amqp.Delivery) string {
	id, _ := d.Headers[HeaderRequestID].(string)
	return id
}

func ridField(id string) zap.Field {
	if id == "" {
		return zap.Skip()
	}
	return zap.String("request_id", id)
}

func (p *Publisher) Publish(ctx context.Context, routingKey string, payload any) error {
	err := p.publish(ctx, routingKey, payload)
	result := "ok"
	if err != nil {
		result = "error"
	}
	metrics.Publish(routingKey, result)
	return err
}

func (p *Publisher) publish(ctx context.Context, routingKey string, payload any) error {
	body, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("publisher: marshal: %w", err)
	}

	msg := newPublishing(ctx, body)

	p.mu.Lock()
	defer p.mu.Unlock()

	if p.conn == nil || p.ch == nil {
		return errors.New("publisher: not connected")
	}
	if err := p.ch.PublishWithContext(ctx, Exchange, routingKey, false, false, msg); err != nil {
		p.log.Warn("publish failed, reopening channel", zap.Error(err))
		if reopenErr := p.openChannel(); reopenErr != nil {
			return fmt.Errorf("publisher: reopen channel: %w", reopenErr)
		}
		if err := p.ch.PublishWithContext(ctx, Exchange, routingKey, false, false, msg); err != nil {
			return fmt.Errorf("publisher: publish retry: %w", err)
		}
	}
	return nil
}

func (p *Publisher) Close() error {
	p.closeOnce.Do(func() { close(p.done) })
	p.connected.Store(false)
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.conn == nil {
		return nil
	}
	return p.conn.Close()
}
