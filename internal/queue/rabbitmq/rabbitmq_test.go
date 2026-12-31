package rabbitmq

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"
	"github.com/voidrunr/go-avatar/internal/domain"
	"github.com/voidrunr/go-avatar/internal/resilience"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
)

func TestNewPublisherRejectsInvalidURL(t *testing.T) {
	t.Parallel()
	if _, err := NewPublisher("://bad", "avatars"); err == nil {
		t.Fatal("expected dial error")
	}
}

func TestNewConsumerDoesNotDial(t *testing.T) {
	t.Parallel()
	if c := NewConsumer("://bad", "avatars", slog.Default()); c == nil {
		t.Fatal("nil consumer")
	}
}

func TestCloseNilPublisher(t *testing.T) {
	t.Parallel()
	if err := (&Publisher{}).Close(); err != nil {
		t.Fatalf("publisher close: %v", err)
	}
}

func TestRetryCount(t *testing.T) {
	t.Parallel()
	if got := retryCount(amqp.Table{"x-retry-count": int32(2)}); got != 2 {
		t.Fatalf("got=%d", got)
	}
	if got := retryCount(amqp.Table{"x-retry-count": int64(3)}); got != 3 {
		t.Fatalf("got=%d", got)
	}
	if got := retryCount(nil); got != 0 {
		t.Fatalf("got=%d", got)
	}
}

type fakeAcknowledger struct {
	acked   int
	nacked  int
	requeue bool
}

func (a *fakeAcknowledger) Ack(uint64, bool) error {
	a.acked++
	return nil
}

func (a *fakeAcknowledger) Nack(_ uint64, _ bool, requeue bool) error {
	a.nacked++
	a.requeue = requeue
	return nil
}

func (a *fakeAcknowledger) Reject(uint64, bool) error { return nil }

type captureLogHandler struct {
	records  []slog.Record
	contexts []context.Context
}

func (h *captureLogHandler) Enabled(context.Context, slog.Level) bool { return true }
func (h *captureLogHandler) Handle(ctx context.Context, record slog.Record) error {
	h.contexts = append(h.contexts, ctx)
	h.records = append(h.records, record.Clone())
	return nil
}
func (h *captureLogHandler) WithAttrs([]slog.Attr) slog.Handler { return h }
func (h *captureLogHandler) WithGroup(string) slog.Handler      { return h }

func useCompositePropagator(t *testing.T) {
	t.Helper()
	previous := otel.GetTextMapPropagator()
	otel.SetTextMapPropagator(propagation.NewCompositeTextMapPropagator(
		propagation.TraceContext{},
		propagation.Baggage{},
	))
	t.Cleanup(func() { otel.SetTextMapPropagator(previous) })
}

func traceTestContext(t *testing.T) (context.Context, trace.TraceID, trace.SpanID) {
	t.Helper()
	traceID, err := trace.TraceIDFromHex("4bf92f3577b34da6a3ce929d0e0e4736")
	if err != nil {
		t.Fatal(err)
	}
	spanID, err := trace.SpanIDFromHex("00f067aa0ba902b7")
	if err != nil {
		t.Fatal(err)
	}
	sc := trace.NewSpanContext(trace.SpanContextConfig{
		TraceID:    traceID,
		SpanID:     spanID,
		TraceFlags: trace.FlagsSampled,
	})
	return trace.ContextWithSpanContext(context.Background(), sc), traceID, spanID
}

func TestHandleFailureRetriesWithTraceContext(t *testing.T) {
	t.Parallel()
	capture := &captureLogHandler{}
	consumer := &Consumer{queue: "avatars", log: slog.New(capture)}
	acker := &fakeAcknowledger{}
	msg := amqp.Delivery{MessageId: "m1", Acknowledger: acker, DeliveryTag: 1, Headers: amqp.Table{}}
	ctx, traceID, spanID := traceTestContext(t)
	var gotQueue, gotReason string
	var gotRetry int
	var gotTraceID trace.TraceID
	err := consumer.handleFailure(ctx, msg, errors.New("temporary failure"), func(pubCtx context.Context, queue string, _ amqp.Delivery, retry int, reason string) error {
		gotQueue = queue
		gotRetry = retry
		gotReason = reason
		gotTraceID = trace.SpanContextFromContext(pubCtx).TraceID()
		return nil
	})
	if err != nil {
		t.Fatalf("handleFailure: %v", err)
	}
	if gotQueue != "avatars.retry.5s" || gotRetry != 1 || gotReason != "temporary failure" {
		t.Fatalf("queue=%q retry=%d reason=%q", gotQueue, gotRetry, gotReason)
	}
	if gotTraceID != traceID {
		t.Fatalf("publish trace_id=%s want=%s", gotTraceID, traceID)
	}
	if acker.acked != 1 || acker.nacked != 0 {
		t.Fatalf("acked=%d nacked=%d", acker.acked, acker.nacked)
	}
	if len(capture.records) != 1 || capture.records[0].Message != "retrying message" || capture.records[0].Level != slog.LevelWarn {
		t.Fatalf("logs=%+v", capture.records)
	}
	if got := trace.SpanContextFromContext(capture.contexts[0]); got.TraceID() != traceID || got.SpanID() != spanID {
		t.Fatalf("log span=%v want trace=%s span=%s", got, traceID, spanID)
	}
}

func TestHandleFailureRoutesToDLQ(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		err     error
		headers amqp.Table
		retry   int
	}{
		{name: "permanent", err: fmt.Errorf("%w: bad image", domain.ErrPermanent), headers: amqp.Table{}, retry: 0},
		{name: "retry exhausted", err: errors.New("still failing"), headers: amqp.Table{"x-retry-count": int32(len(retrySpecs))}, retry: len(retrySpecs)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			capture := &captureLogHandler{}
			consumer := &Consumer{queue: "avatars", log: slog.New(capture)}
			acker := &fakeAcknowledger{}
			msg := amqp.Delivery{MessageId: "m2", Acknowledger: acker, DeliveryTag: 1, Headers: tt.headers}
			ctx, traceID, spanID := traceTestContext(t)
			var gotQueue string
			var gotRetry int
			var gotTraceID trace.TraceID
			if err := consumer.handleFailure(ctx, msg, tt.err, func(pubCtx context.Context, queue string, _ amqp.Delivery, retry int, _ string) error {
				gotQueue = queue
				gotRetry = retry
				gotTraceID = trace.SpanContextFromContext(pubCtx).TraceID()
				return nil
			}); err != nil {
				t.Fatalf("handleFailure: %v", err)
			}
			if gotQueue != "avatars.dlq" || gotRetry != tt.retry {
				t.Fatalf("queue=%q retry=%d", gotQueue, gotRetry)
			}
			if gotTraceID != traceID {
				t.Fatalf("publish trace_id=%s want=%s", gotTraceID, traceID)
			}
			if acker.acked != 1 || acker.nacked != 0 {
				t.Fatalf("acked=%d nacked=%d", acker.acked, acker.nacked)
			}
			if len(capture.records) != 1 || capture.records[0].Level != slog.LevelError || capture.records[0].Message != "sending message to dlq" {
				t.Fatalf("logs=%+v", capture.records)
			}
			if got := trace.SpanContextFromContext(capture.contexts[0]); got.TraceID() != traceID || got.SpanID() != spanID {
				t.Fatalf("log span=%v want trace=%s span=%s", got, traceID, spanID)
			}
		})
	}
}

func TestHandleFailureRequeuesOnPublishError(t *testing.T) {
	t.Parallel()
	capture := &captureLogHandler{}
	consumer := &Consumer{queue: "avatars", log: slog.New(capture)}
	tests := []struct {
		name    string
		err     error
		wantErr string
	}{
		{name: "retry publish", err: errors.New("temporary"), wantErr: "publish retry"},
		{name: "dlq publish", err: domain.ErrPermanent, wantErr: "publish dlq"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			acker := &fakeAcknowledger{}
			msg := amqp.Delivery{MessageId: "m3", Acknowledger: acker, DeliveryTag: 1, Headers: amqp.Table{}}
			err := consumer.handleFailure(context.Background(), msg, tt.err, func(context.Context, string, amqp.Delivery, int, string) error {
				return errors.New("publish failed")
			})
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("err=%v", err)
			}
			if acker.acked != 0 || acker.nacked != 1 || !acker.requeue {
				t.Fatalf("acked=%d nacked=%d requeue=%v", acker.acked, acker.nacked, acker.requeue)
			}
		})
	}
}

func TestRepublishHeadersCopiesAndPropagatesTrace(t *testing.T) {
	useCompositePropagator(t)
	ctx, traceID, spanID := traceTestContext(t)
	original := amqp.Table{"existing": "value", "traceparent": "stale"}

	headers := republishHeaders(ctx, original, 2, "failed")
	if _, ok := original[retryHeader]; ok {
		t.Fatal("original headers mutated")
	}
	if _, ok := original[reasonHeader]; ok {
		t.Fatal("original headers mutated")
	}
	if headers["existing"] != "value" || headers[retryHeader] != int32(2) || headers[reasonHeader] != "failed" {
		t.Fatalf("headers=%v", headers)
	}
	if got, want := headers["traceparent"], fmt.Sprintf("00-%s-%s-01", traceID, spanID); got != want {
		t.Fatalf("traceparent=%v want=%s", got, want)
	}

	noTrace := republishHeaders(context.Background(), original, 1, "failed")
	if _, ok := noTrace["traceparent"]; ok {
		t.Fatalf("unexpected traceparent=%v", noTrace["traceparent"])
	}
}

type fakeMessagePublisher struct {
	err     error
	publish amqp.Publishing
	queue   string
}

func (f *fakeMessagePublisher) PublishWithContext(_ context.Context, _ string, queue string, _, _ bool, msg amqp.Publishing) error {
	f.queue = queue
	f.publish = msg
	return f.err
}

func TestRepublishCreatesProducerSpanAndRecordsError(t *testing.T) {
	useCompositePropagator(t)
	previous := otel.GetTracerProvider()
	recorder := tracetest.NewSpanRecorder()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
	otel.SetTracerProvider(provider)
	t.Cleanup(func() {
		otel.SetTracerProvider(previous)
		_ = provider.Shutdown(context.Background())
	})

	ctx, traceID, _ := traceTestContext(t)
	publishErr := errors.New("publish failed")
	publisher := &fakeMessagePublisher{err: publishErr}
	msg := amqp.Delivery{MessageId: "m6", Headers: amqp.Table{"existing": "value"}}
	err := republish(ctx, publisher, "avatars.retry.5s", msg, 1, "failed")
	if !errors.Is(err, publishErr) {
		t.Fatalf("err=%v", err)
	}
	if publisher.queue != "avatars.retry.5s" || publisher.publish.MessageId != "m6" {
		t.Fatalf("queue=%q message=%q", publisher.queue, publisher.publish.MessageId)
	}
	if publisher.publish.Headers[retryHeader] != int32(1) || publisher.publish.Headers[reasonHeader] != "failed" {
		t.Fatalf("headers=%v", publisher.publish.Headers)
	}
	if _, ok := publisher.publish.Headers["traceparent"]; !ok {
		t.Fatal("missing traceparent")
	}
	spans := recorder.Ended()
	if len(spans) != 1 {
		t.Fatalf("spans=%d", len(spans))
	}
	span := spans[0]
	if span.SpanKind() != trace.SpanKindProducer || span.SpanContext().TraceID() != traceID || span.Status().Code != codes.Error {
		t.Fatalf("kind=%v trace=%s status=%v", span.SpanKind(), span.SpanContext().TraceID(), span.Status())
	}
	attrs := make(map[attribute.Key]attribute.Value)
	for _, attr := range span.Attributes() {
		attrs[attr.Key] = attr.Value
	}
	if attrs["messaging.destination.name"].AsString() != "avatars.retry.5s" || attrs["messaging.operation"].AsString() != "publish" {
		t.Fatalf("attrs=%v", attrs)
	}
}

func TestHandleDeliveryCreatesConsumerSpan(t *testing.T) {
	useCompositePropagator(t)
	previous := otel.GetTracerProvider()
	recorder := tracetest.NewSpanRecorder()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
	otel.SetTracerProvider(provider)
	t.Cleanup(func() {
		otel.SetTracerProvider(previous)
		_ = provider.Shutdown(context.Background())
	})

	ctx, traceID, parentSpanID := traceTestContext(t)
	consumer := &Consumer{queue: "avatars", log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	acker := &fakeAcknowledger{}
	msg := amqp.Delivery{
		MessageId:    "m4",
		Acknowledger: acker,
		DeliveryTag:  1,
		Headers:      amqp.Table{"traceparent": fmt.Sprintf("00-%s-%s-01", traceID, parentSpanID)},
		Body:         []byte("payload"),
	}
	var gotBody string
	if err := consumer.handleDelivery(ctx, nil, msg, func(handlerCtx context.Context, body []byte) error {
		gotBody = string(body)
		if !trace.SpanContextFromContext(handlerCtx).IsValid() {
			return errors.New("handler context has no span")
		}
		return nil
	}); err != nil {
		t.Fatalf("handleDelivery: %v", err)
	}
	if gotBody != "payload" || acker.acked != 1 || acker.nacked != 0 {
		t.Fatalf("body=%q acked=%d nacked=%d", gotBody, acker.acked, acker.nacked)
	}
	ended := recorder.Ended()
	if len(ended) != 1 {
		t.Fatalf("ended spans=%d", len(ended))
	}
	span := ended[0]
	if span.SpanKind() != trace.SpanKindConsumer || span.SpanContext().TraceID() != traceID || span.Parent().SpanID() != parentSpanID {
		t.Fatalf("span kind=%v trace=%s parent=%s want trace=%s parent=%s", span.SpanKind(), span.SpanContext().TraceID(), span.Parent().SpanID(), traceID, parentSpanID)
	}
}

func TestHandleDeliveryNacksWhenContextCanceled(t *testing.T) {
	consumer := &Consumer{queue: "avatars", log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	acker := &fakeAcknowledger{}
	msg := amqp.Delivery{MessageId: "m5", Acknowledger: acker, DeliveryTag: 1, Headers: amqp.Table{}}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := consumer.handleDelivery(ctx, nil, msg, func(context.Context, []byte) error {
		return errors.New("processing canceled")
	}); err != nil {
		t.Fatalf("handleDelivery: %v", err)
	}
	if acker.acked != 0 || acker.nacked != 1 || !acker.requeue {
		t.Fatalf("acked=%d nacked=%d requeue=%v", acker.acked, acker.nacked, acker.requeue)
	}
}

func TestQueueDepthPropagatesProbeError(t *testing.T) {
	t.Parallel()
	publisher := &Publisher{url: "://bad", queue: "avatars"}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if _, err := publisher.QueueDepth(ctx); err == nil {
		t.Fatal("expected queue probe error")
	}
}

func TestRunProbeRPCUnblocksOnCancel(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	started := make(chan struct{})
	release := make(chan struct{})
	canceled := false
	done := make(chan error, 1)
	go func() {
		_, err := runProbeRPC(ctx, func() {
			canceled = true
			close(release)
		}, func() (amqp.Queue, error) {
			close(started)
			<-release
			return amqp.Queue{}, errors.New("connection closed")
		})
		done <- err
	}()

	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("probe RPC did not start")
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err=%v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("probe RPC did not return after context cancellation")
	}
	if !canceled {
		t.Fatal("probe connection was not aborted on cancellation")
	}
}

func TestRunProbeRPCReturnsResult(t *testing.T) {
	t.Parallel()
	want := amqp.Queue{Name: "avatars", Messages: 7}
	got, err := runProbeRPC(context.Background(), func() { t.Fatal("unexpected abort") }, func() (amqp.Queue, error) {
		return want, nil
	})
	if err != nil {
		t.Fatalf("err=%v", err)
	}
	if got != want {
		t.Fatalf("got=%+v want=%+v", got, want)
	}
}

func TestCompleteCancellationReleasesHalfOpenSlot(t *testing.T) {
	now := time.Unix(1000, 0)
	breaker := resilience.New(resilience.Config{
		MaxFailures: 1,
		OpenTimeout: time.Second,
		Now:         func() time.Time { return now },
	})
	publisher := &Publisher{breaker: breaker}
	permit, err := breaker.Allow()
	if err != nil {
		t.Fatalf("allow: %v", err)
	}
	publisher.complete(context.Background(), permit, errors.New("rabbit down"))
	if breaker.State() != resilience.StateOpen {
		t.Fatalf("state=%v", breaker.State())
	}
	now = now.Add(2 * time.Second)
	permit, err = breaker.Allow()
	if err != nil {
		t.Fatalf("probe allow: %v", err)
	}
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	publisher.complete(canceled, permit, context.Canceled)
	if breaker.State() != resilience.StateHalfOpen {
		t.Fatalf("state=%v", breaker.State())
	}
	permit, err = breaker.Allow()
	if err != nil {
		t.Fatalf("allow after cancel: %v", err)
	}
	publisher.complete(context.Background(), permit, nil)
	if breaker.State() != resilience.StateClosed {
		t.Fatalf("state=%v", breaker.State())
	}
}

func TestQueueDepthDoesNotUsePublishMutex(t *testing.T) {
	t.Parallel()
	publisher := &Publisher{url: "://bad", queue: "avatars"}
	publisher.mu.Lock()
	defer publisher.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := publisher.QueueDepth(ctx)
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("expected queue probe error")
		}
	case <-ctx.Done():
		t.Fatal("QueueDepth blocked on publish mutex")
	}
}
