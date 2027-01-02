package rabbitmq

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"math/rand/v2"
	"net"
	"sync"
	"sync/atomic"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"
	"github.com/voidrunr/go-avatar/internal/domain"
	"github.com/voidrunr/go-avatar/internal/resilience"
	"github.com/voidrunr/go-avatar/internal/telemetry"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
)

const (
	dlqSuffix    = ".dlq"
	retryHeader  = "x-retry-count"
	reasonHeader = "x-error-reason"
)

type retrySpec struct {
	suffix string
	delay  time.Duration
}

var retrySpecs = []retrySpec{
	{".retry.5s", 5 * time.Second},
	{".retry.30s", 30 * time.Second},
	{".retry.2m", 2 * time.Minute},
}

func declareTopology(ch *amqp.Channel, queue string) error {
	if _, err := ch.QueueDeclare(queue, true, false, false, false, nil); err != nil {
		return fmt.Errorf("queue declare: %w", err)
	}
	if _, err := ch.QueueDeclare(queue+dlqSuffix, true, false, false, false, nil); err != nil {
		return fmt.Errorf("dlq declare: %w", err)
	}
	for _, spec := range retrySpecs {
		args := amqp.Table{
			"x-message-ttl":             int32(spec.delay.Milliseconds()),
			"x-dead-letter-exchange":    "",
			"x-dead-letter-routing-key": queue,
		}
		if _, err := ch.QueueDeclare(queue+spec.suffix, true, false, false, false, args); err != nil {
			return fmt.Errorf("retry queue declare %s: %w", spec.suffix, err)
		}
	}
	return nil
}

func dial(ctx context.Context, url string) (*amqp.Connection, *amqp.Channel, error) {
	conn, ch, _, err := dialTracked(ctx, url)
	return conn, ch, err
}

func dialTracked(ctx context.Context, url string) (*amqp.Connection, *amqp.Channel, net.Conn, error) {
	dialer := &net.Dialer{Timeout: 5 * time.Second}
	var raw net.Conn
	conn, err := amqp.DialConfig(url, amqp.Config{
		Heartbeat: 10 * time.Second,
		Locale:    "en_US",
		Dial: func(network, addr string) (net.Conn, error) {
			c, err := dialer.DialContext(ctx, network, addr)
			if err == nil {
				raw = c
			}
			return c, err
		},
	})
	if err != nil {
		return nil, nil, nil, fmt.Errorf("rabbit dial: %w", err)
	}
	ch, err := conn.Channel()
	if err != nil {
		_ = conn.Close()
		if raw != nil {
			_ = raw.Close()
		}
		return nil, nil, nil, fmt.Errorf("rabbit channel: %w", err)
	}
	return conn, ch, raw, nil
}

type Publisher struct {
	mu    sync.Mutex
	url   string
	queue string
	conn  *amqp.Connection
	ch    *amqp.Channel

	probeMu   sync.Mutex
	probeConn *amqp.Connection
	probeCh   *amqp.Channel
	probeRaw  net.Conn

	breaker *resilience.Breaker
}

func NewPublisher(url, queue string) (*Publisher, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	conn, ch, err := dial(ctx, url)
	if err != nil {
		return nil, err
	}
	if err := declareTopology(ch, queue); err != nil {
		_ = ch.Close()
		_ = conn.Close()
		return nil, err
	}
	return &Publisher{
		url:     url,
		queue:   queue,
		conn:    conn,
		ch:      ch,
		breaker: resilience.New(resilience.Config{Name: "rabbitmq"}),
	}, nil
}

func startPublishSpan(ctx context.Context, queue, messageID string) (context.Context, trace.Span) {
	return otel.Tracer("go-avatar/queue/rabbitmq").Start(ctx, "rabbitmq.publish",
		trace.WithSpanKind(trace.SpanKindProducer),
		trace.WithAttributes(
			attribute.String("messaging.system", "rabbitmq"),
			attribute.String("messaging.destination.name", queue),
			attribute.String("messaging.message.id", messageID),
			attribute.String("messaging.operation", "publish"),
		),
	)
}

func (p *Publisher) Publish(ctx context.Context, event domain.OutboxEvent) (retErr error) {
	ctx, span := startPublishSpan(ctx, p.queue, event.EventID)
	defer span.End()
	permit, err := p.breaker.Allow()
	if err != nil {
		telemetry.RecordSpanError(span, err)
		return err
	}
	defer func() { p.complete(ctx, permit, retErr) }()
	opCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	p.mu.Lock()
	defer p.mu.Unlock()
	if err := p.ensure(opCtx); err != nil {
		telemetry.RecordSpanError(span, err)
		return err
	}
	headers := amqp.Table{}
	if traceParent := telemetry.InjectTraceParent(opCtx); traceParent != "" {
		headers["traceparent"] = traceParent
	}
	err = p.ch.PublishWithContext(opCtx, "", p.queue, false, false, amqp.Publishing{
		ContentType:  "application/json",
		DeliveryMode: amqp.Persistent,
		MessageId:    event.EventID,
		Type:         event.EventType,
		Timestamp:    time.Now().UTC(),
		Headers:      headers,
		Body:         event.Payload,
	})
	if err != nil {
		p.resetLocked()
		telemetry.RecordSpanError(span, err)
		return err
	}
	return nil
}

func (p *Publisher) complete(ctx context.Context, permit *resilience.Permit, err error) {
	if permit == nil {
		return
	}
	switch {
	case resilience.IsCanceled(ctx, err):
		permit.Cancel()
	case err == nil:
		permit.Success()
	default:
		permit.Failure()
	}
}

func (p *Publisher) ensure(ctx context.Context) error {
	if p.ch != nil && !p.ch.IsClosed() && p.conn != nil && !p.conn.IsClosed() {
		return nil
	}
	p.resetLocked()
	conn, ch, err := dial(ctx, p.url)
	if err != nil {
		return err
	}
	if err := declareTopology(ch, p.queue); err != nil {
		_ = ch.Close()
		_ = conn.Close()
		return err
	}
	p.conn, p.ch = conn, ch
	return nil
}

func (p *Publisher) resetLocked() {
	if p.ch != nil {
		_ = p.ch.Close()
		p.ch = nil
	}
	if p.conn != nil {
		_ = p.conn.Close()
		p.conn = nil
	}
}

func (p *Publisher) Health(ctx context.Context) error {
	_, err := p.probe(ctx)
	return err
}

func (p *Publisher) QueueDepth(ctx context.Context) (int, error) {
	q, err := p.probe(ctx)
	if err != nil {
		return 0, err
	}
	return q.Messages, nil
}

func (p *Publisher) probe(ctx context.Context) (_ amqp.Queue, retErr error) {
	if err := ctx.Err(); err != nil {
		return amqp.Queue{}, err
	}
	permit, err := p.breaker.Allow()
	if err != nil {
		return amqp.Queue{}, err
	}
	defer func() { p.complete(ctx, permit, retErr) }()
	p.probeMu.Lock()
	defer p.probeMu.Unlock()
	if err := p.ensureProbeLocked(ctx); err != nil {
		return amqp.Queue{}, err
	}
	ch := p.probeCh
	q, err := runProbeRPC(ctx, p.abortProbeLocked, func() (amqp.Queue, error) {
		return ch.QueueDeclarePassive(p.queue, true, false, false, false, nil)
	})
	if err != nil {
		p.resetProbeLocked()
		return amqp.Queue{}, err
	}
	return q, nil
}

type probeResult struct {
	q   amqp.Queue
	err error
}

func runProbeRPC(ctx context.Context, onCancel func(), rpc func() (amqp.Queue, error)) (amqp.Queue, error) {
	resultCh := make(chan probeResult, 1)
	go func() {
		q, err := rpc()
		resultCh <- probeResult{q: q, err: err}
	}()
	select {
	case res := <-resultCh:
		return res.q, res.err
	case <-ctx.Done():
		onCancel()
		return amqp.Queue{}, ctx.Err()
	}
}

func (p *Publisher) ensureProbeLocked(ctx context.Context) error {
	if p.probeCh != nil && !p.probeCh.IsClosed() && p.probeConn != nil && !p.probeConn.IsClosed() {
		return nil
	}
	p.resetProbeLocked()
	conn, ch, raw, err := dialTracked(ctx, p.url)
	if err != nil {
		return err
	}
	p.probeConn, p.probeCh, p.probeRaw = conn, ch, raw
	return nil
}

func (p *Publisher) abortProbeLocked() {
	if p.probeRaw != nil {
		_ = p.probeRaw.Close()
		p.probeRaw = nil
	}
	p.probeCh = nil
	p.probeConn = nil
}

func (p *Publisher) resetProbeLocked() {
	if p.probeRaw != nil {
		_ = p.probeRaw.Close()
		p.probeRaw = nil
	}
	if p.probeCh != nil {
		_ = p.probeCh.Close()
		p.probeCh = nil
	}
	if p.probeConn != nil {
		_ = p.probeConn.Close()
		p.probeConn = nil
	}
}

func (p *Publisher) Close() error {
	p.mu.Lock()
	p.resetLocked()
	p.mu.Unlock()
	p.probeMu.Lock()
	p.resetProbeLocked()
	p.probeMu.Unlock()
	return nil
}

type Consumer struct {
	url   string
	queue string
	log   *slog.Logger
	ready atomic.Bool
}

func NewConsumer(url, queue string, log *slog.Logger) *Consumer {
	return &Consumer{url: url, queue: queue, log: log}
}

func (c *Consumer) Ready() bool {
	return c != nil && c.ready.Load()
}

func (c *Consumer) Consume(ctx context.Context, handler func(context.Context, []byte) error) error {
	backoff := time.Second
	for {
		if ctx.Err() != nil {
			return nil
		}
		err := c.consumeOnce(ctx, handler)
		if err == nil || ctx.Err() != nil {
			return nil
		}
		c.log.ErrorContext(ctx, "consumer disconnected, reconnecting", "err", err, "backoff", backoff.String())
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(jitter(backoff)):
		}
		backoff *= 2
		if backoff > 30*time.Second {
			backoff = 30 * time.Second
		}
	}
}

func (c *Consumer) consumeOnce(ctx context.Context, handler func(context.Context, []byte) error) error {
	c.ready.Store(false)
	defer c.ready.Store(false)
	conn, ch, err := dial(ctx, c.url)
	if err != nil {
		return err
	}
	defer func() { _ = ch.Close(); _ = conn.Close() }()
	if err := declareTopology(ch, c.queue); err != nil {
		return err
	}
	if err := ch.Qos(10, 0, false); err != nil {
		return fmt.Errorf("qos: %w", err)
	}
	msgs, err := ch.Consume(c.queue, "", false, false, false, false, nil)
	if err != nil {
		return fmt.Errorf("consume: %w", err)
	}
	c.ready.Store(true)
	connClosed := conn.NotifyClose(make(chan *amqp.Error, 1))
	chClosed := ch.NotifyClose(make(chan *amqp.Error, 1))
	for {
		select {
		case <-ctx.Done():
			return nil
		case err := <-connClosed:
			if err != nil {
				return err
			}
			return errors.New("rabbit connection closed")
		case err := <-chClosed:
			if err != nil {
				return err
			}
			return errors.New("rabbit channel closed")
		case msg, ok := <-msgs:
			if !ok {
				return errors.New("rabbit deliveries channel closed")
			}
			if err := c.handleDelivery(ctx, ch, msg, handler); err != nil {
				return err
			}
		}
	}
}

func (c *Consumer) handleDelivery(ctx context.Context, ch *amqp.Channel, msg amqp.Delivery, handler func(context.Context, []byte) error) error {
	traceCtx := ctx
	if tp, ok := msg.Headers["traceparent"].(string); ok {
		traceCtx = telemetry.ExtractTraceParent(traceCtx, tp)
	}
	traceCtx, span := otel.Tracer("go-avatar/queue/rabbitmq").Start(traceCtx, "rabbitmq.consume",
		trace.WithSpanKind(trace.SpanKindConsumer),
		trace.WithAttributes(
			attribute.String("messaging.system", "rabbitmq"),
			attribute.String("messaging.destination.name", c.queue),
			attribute.String("messaging.message.id", msg.MessageId),
			attribute.String("messaging.operation", "process"),
		),
	)
	defer span.End()
	processCtx, cancel := context.WithTimeout(traceCtx, 30*time.Second)
	err := handler(processCtx, msg.Body)
	cancel()
	telemetry.RecordSpanError(span, err)
	if err == nil {
		ackErr := msg.Ack(false)
		telemetry.RecordSpanError(span, ackErr)
		return ackErr
	}
	if ctx.Err() != nil {
		nackErr := msg.Nack(false, true)
		telemetry.RecordSpanError(span, nackErr)
		return nackErr
	}
	failureErr := c.handleFailure(traceCtx, msg, err, func(traceCtx context.Context, queue string, msg amqp.Delivery, retry int, reason string) error {
		return republish(traceCtx, ch, queue, msg, retry, reason)
	})
	telemetry.RecordSpanError(span, failureErr)
	return failureErr
}

type publishFunc func(context.Context, string, amqp.Delivery, int, string) error

func (c *Consumer) handleFailure(traceCtx context.Context, msg amqp.Delivery, err error, publish publishFunc) error {
	current := retryCount(msg.Headers)
	next := current + 1
	if errors.Is(err, domain.ErrPermanent) || next > len(retrySpecs) {
		c.log.ErrorContext(traceCtx, "sending message to dlq", "message_id", msg.MessageId, "retry_count", current, "err", err)
		if err := publish(traceCtx, c.queue+dlqSuffix, msg, current, err.Error()); err != nil {
			_ = msg.Nack(false, true)
			return fmt.Errorf("publish dlq: %w", err)
		}
		return msg.Ack(false)
	}
	spec := retrySpecs[next-1]
	c.log.WarnContext(traceCtx, "retrying message", "message_id", msg.MessageId, "retry_count", next, "delay", spec.delay.String(), "err", err)
	if err := publish(traceCtx, c.queue+spec.suffix, msg, next, err.Error()); err != nil {
		_ = msg.Nack(false, true)
		return fmt.Errorf("publish retry: %w", err)
	}
	return msg.Ack(false)
}

type messagePublisher interface {
	PublishWithContext(context.Context, string, string, bool, bool, amqp.Publishing) error
}

func republishHeaders(ctx context.Context, headers amqp.Table, retry int, reason string) amqp.Table {
	copied := make(amqp.Table, len(headers)+3)
	maps.Copy(copied, headers)
	copied[retryHeader] = int32(retry)
	copied[reasonHeader] = reason
	delete(copied, "traceparent")
	if trace.SpanContextFromContext(ctx).IsValid() {
		if traceParent := telemetry.InjectTraceParent(ctx); traceParent != "" {
			copied["traceparent"] = traceParent
		}
	}
	return copied
}

func republish(ctx context.Context, ch messagePublisher, queue string, msg amqp.Delivery, retry int, reason string) error {
	ctx, span := startPublishSpan(ctx, queue, msg.MessageId)
	defer span.End()
	headers := republishHeaders(ctx, msg.Headers, retry, reason)
	contentType := msg.ContentType
	if contentType == "" {
		contentType = "application/json"
	}
	pubCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	err := ch.PublishWithContext(pubCtx, "", queue, false, false, amqp.Publishing{
		ContentType:  contentType,
		DeliveryMode: amqp.Persistent,
		MessageId:    msg.MessageId,
		Type:         msg.Type,
		Timestamp:    time.Now().UTC(),
		Headers:      headers,
		Body:         msg.Body,
	})
	telemetry.RecordSpanError(span, err)
	return err
}

func retryCount(headers amqp.Table) int {
	switch n := headers[retryHeader].(type) {
	case int32:
		return int(n)
	case int64:
		return int(n)
	}
	return 0
}

func jitter(d time.Duration) time.Duration {
	if d <= 0 {
		return time.Second
	}
	return time.Duration(float64(d) * (0.8 + rand.Float64()*0.4))
}
