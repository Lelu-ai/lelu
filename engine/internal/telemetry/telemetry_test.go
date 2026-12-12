package telemetry

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/attribute"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
)

// spanRecorder keeps ended spans in memory.
type spanRecorder struct {
	mu       sync.Mutex
	ended    []sdktrace.ReadOnlySpan
	shutdown bool
}

func (r *spanRecorder) OnStart(context.Context, sdktrace.ReadWriteSpan) {}
func (r *spanRecorder) OnEnd(s sdktrace.ReadOnlySpan) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.ended = append(r.ended, s)
}
func (r *spanRecorder) Shutdown(context.Context) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.shutdown = true
	return nil
}
func (r *spanRecorder) ForceFlush(context.Context) error { return nil }

func (r *spanRecorder) Ended() []sdktrace.ReadOnlySpan {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]sdktrace.ReadOnlySpan(nil), r.ended...)
}

func TestDisabledProvider(t *testing.T) {
	p, err := InitProvider(Config{Enabled: false})
	require.NoError(t, err)
	require.NotNil(t, p.Tracer())
	assert.Nil(t, p.tp, "disabled telemetry installs no SDK provider")

	_, span := p.StartSpan(context.Background(), "op", attribute.String("k", "v"))
	require.NotNil(t, span)
	span.End()

	assert.NoError(t, p.Shutdown(context.Background()))
}

// newRecordingProvider builds a Provider over an in-memory span recorder,
// the same shape InitProvider returns when enabled.
func newRecordingProvider(t *testing.T) (*Provider, *spanRecorder) {
	t.Helper()
	rec := &spanRecorder{}
	tp := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(rec))
	t.Cleanup(func() { _ = tp.Shutdown(context.Background()) })
	return &Provider{tp: tp, tracer: tp.Tracer(serviceName)}, rec
}

func TestStartSpanSetsAttributes(t *testing.T) {
	p, rec := newRecordingProvider(t)

	ctx, parent := p.StartSpan(context.Background(), "parent", attribute.String("agent", "a1"))
	_, child := p.StartSpan(ctx, "child")
	child.End()
	parent.End()

	spans := rec.Ended()
	require.Len(t, spans, 2)
	byName := map[string]sdktrace.ReadOnlySpan{}
	for _, s := range spans {
		byName[s.Name()] = s
	}
	assert.Equal(t, []attribute.KeyValue{attribute.String("agent", "a1")}, byName["parent"].Attributes())
	assert.Empty(t, byName["child"].Attributes())
	assert.Equal(t, byName["parent"].SpanContext().SpanID(), byName["child"].Parent().SpanID(),
		"the returned context carries the span")
	assert.Equal(t, serviceName, byName["parent"].InstrumentationScope().Name)
}

func TestRecordErrorAndSetAttributes(t *testing.T) {
	p, rec := newRecordingProvider(t)
	_, span := p.StartSpan(context.Background(), "op")
	RecordError(span, nil)
	RecordError(span, errors.New("boom"))
	SetAttributes(span, attribute.Int("n", 3))
	span.End()

	spans := rec.Ended()
	require.Len(t, spans, 1)
	events := spans[0].Events()
	require.Len(t, events, 1, "a nil error records nothing")
	assert.Equal(t, "exception", events[0].Name)
	assert.Contains(t, spans[0].Attributes(), attribute.Int("n", 3))

	// Nil spans are tolerated.
	RecordError(nil, errors.New("x"))
	SetAttributes(nil, attribute.Int("n", 1))
}

func TestShutdownShutsDownTheSDKProvider(t *testing.T) {
	p, rec := newRecordingProvider(t)
	require.NoError(t, p.Shutdown(context.Background()))
	rec.mu.Lock()
	defer rec.mu.Unlock()
	assert.True(t, rec.shutdown)
}
