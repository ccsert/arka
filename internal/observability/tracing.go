package observability

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

// SpanAttr is a strongly-typed tracing attribute.
type SpanAttr struct {
	Key   string
	Value string
}

type spanContextKey struct{}

type traceContext struct {
	traceID string
	spanID  string
	flags   string
}

type completedSpan struct {
	TraceID           string     `json:"traceId"`
	SpanID            string     `json:"spanId"`
	ParentSpanID      string     `json:"parentSpanId,omitempty"`
	Name              string     `json:"name"`
	Kind              int        `json:"kind"`
	StartTimeUnixNano string     `json:"startTimeUnixNano"`
	EndTimeUnixNano   string     `json:"endTimeUnixNano"`
	Attributes        []otlpAttr `json:"attributes,omitempty"`
	Status            otlpStatus `json:"status"`
}

type otlpAttr struct {
	Key   string        `json:"key"`
	Value otlpAttrValue `json:"value"`
}

type otlpAttrValue struct {
	StringValue string `json:"stringValue"`
}

type otlpStatus struct {
	Code    int    `json:"code"` // 1=OK, 2=ERROR
	Message string `json:"message,omitempty"`
}

// Tracer provides zero-dependency W3C traceparent propagation and optional async OTLP/HTTP JSON export
// when OTEL_EXPORTER_OTLP_ENDPOINT is configured. Background export goroutine is tracked by WaitGroup.
type Tracer struct {
	serviceName string
	endpoint    string
	client      *http.Client

	ch     chan completedSpan
	done   chan struct{}
	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup
}

func NewTracer(serviceName, otlpEndpoint string) *Tracer {
	if serviceName == "" {
		serviceName = "arka"
	}
	ep := strings.TrimSpace(otlpEndpoint)
	if ep != "" {
		ep = strings.TrimRight(ep, "/")
		if !strings.HasSuffix(ep, "/v1/traces") {
			ep += "/v1/traces"
		}
	}
	t := &Tracer{
		serviceName: serviceName,
		endpoint:    ep,
		client:      &http.Client{Timeout: 5 * time.Second},
	}
	if ep != "" {
		t.ch = make(chan completedSpan, 512)
		t.done = make(chan struct{})
		t.ctx, t.cancel = context.WithCancel(context.Background())
		t.wg.Add(1)
		go t.exportLoop()
	}
	return t
}

func (t *Tracer) Enabled() bool {
	return t != nil && t.endpoint != ""
}

func (t *Tracer) Endpoint() string {
	if t == nil {
		return ""
	}
	return t.endpoint
}

// ExtractHTTP parses an incoming W3C traceparent header (00-<traceId>-<spanId>-<flags>) into ctx.
func (t *Tracer) ExtractHTTP(ctx context.Context, r *http.Request) context.Context {
	if r == nil {
		return ctx
	}
	tp := strings.TrimSpace(r.Header.Get("Traceparent"))
	parts := strings.Split(tp, "-")
	if len(parts) == 4 && parts[0] == "00" &&
		validTraceHex(parts[1], 32) && parts[1] != strings.Repeat("0", 32) &&
		validTraceHex(parts[2], 16) && parts[2] != strings.Repeat("0", 16) &&
		validTraceHex(parts[3], 2) {
		return context.WithValue(ctx, spanContextKey{}, traceContext{
			traceID: parts[1],
			spanID:  parts[2],
			flags:   parts[3],
		})
	}
	return ctx
}

func validTraceHex(s string, size int) bool {
	if len(s) != size {
		return false
	}
	for _, c := range s {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

// TraceparentFrom returns a formatted W3C traceparent header value if a trace context is active.
func TraceparentFrom(ctx context.Context) string {
	tc, ok := ctx.Value(spanContextKey{}).(traceContext)
	if !ok || tc.traceID == "" || tc.spanID == "" {
		return ""
	}
	return fmt.Sprintf("00-%s-%s-%s", tc.traceID, tc.spanID, tc.flags)
}

// StartSpan starts a child span (or new root trace) and returns a finish callback.
func (t *Tracer) StartSpan(ctx context.Context, name string, attrs ...SpanAttr) (context.Context, func(err error)) {
	if t == nil {
		return ctx, func(error) {}
	}
	parent, _ := ctx.Value(spanContextKey{}).(traceContext)
	traceID := parent.traceID
	flags := parent.flags
	if traceID == "" {
		traceID = randomHex(16)
		flags = "01"
	}
	spanID := randomHex(8)
	childCtx := context.WithValue(ctx, spanContextKey{}, traceContext{
		traceID: traceID,
		spanID:  spanID,
		flags:   flags,
	})
	traceFlags, _ := strconv.ParseUint(flags, 16, 8)
	if t.endpoint == "" || traceFlags&1 == 0 {
		return childCtx, func(error) {}
	}

	startTime := time.Now().UTC()
	return childCtx, func(err error) {
		st := otlpStatus{Code: 1}
		if err != nil {
			st = otlpStatus{Code: 2, Message: err.Error()}
		}
		oAttrs := make([]otlpAttr, 0, len(attrs))
		for _, a := range attrs {
			oAttrs = append(oAttrs, otlpAttr{
				Key:   a.Key,
				Value: otlpAttrValue{StringValue: a.Value},
			})
		}
		span := completedSpan{
			TraceID:           traceID,
			SpanID:            spanID,
			ParentSpanID:      parent.spanID,
			Name:              name,
			Kind:              1,
			StartTimeUnixNano: fmt.Sprintf("%d", startTime.UnixNano()),
			EndTimeUnixNano:   fmt.Sprintf("%d", time.Now().UTC().UnixNano()),
			Attributes:        oAttrs,
			Status:            st,
		}
		select {
		case t.ch <- span:
		default:
			// Drop non-blocking if exporter queue is saturated to never stall data plane.
		}
	}
}

// Shutdown flushes queued spans and waits for the background exporter to exit cleanly.
func (t *Tracer) Shutdown(ctx context.Context) error {
	if t == nil || t.cancel == nil {
		return nil
	}
	t.cancel()
	select {
	case <-t.done:
		t.wg.Wait()
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (t *Tracer) exportLoop() {
	defer close(t.done)
	defer t.wg.Done()
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()

	batch := make([]completedSpan, 0, 64)
	flush := func() {
		if len(batch) == 0 {
			return
		}
		t.sendBatch(batch)
		batch = batch[:0]
	}

	for {
		select {
		case sp := <-t.ch:
			batch = append(batch, sp)
			if len(batch) >= 64 {
				flush()
			}
		case <-ticker.C:
			flush()
		case <-t.ctx.Done():
			for {
				select {
				case sp := <-t.ch:
					batch = append(batch, sp)
					if len(batch) >= 64 {
						flush()
					}
				default:
					flush()
					return
				}
			}
		}
	}
}

func (t *Tracer) sendBatch(spans []completedSpan) {
	type scopeBlock struct {
		Spans []completedSpan `json:"spans"`
	}
	type resourceBlock struct {
		Resource struct {
			Attributes []otlpAttr `json:"attributes"`
		} `json:"resource"`
		ScopeSpans []scopeBlock `json:"scopeSpans"`
	}
	payload := struct {
		ResourceSpans []resourceBlock `json:"resourceSpans"`
	}{
		ResourceSpans: []resourceBlock{
			{
				ScopeSpans: []scopeBlock{{Spans: spans}},
			},
		},
	}
	payload.ResourceSpans[0].Resource.Attributes = []otlpAttr{
		{Key: "service.name", Value: otlpAttrValue{StringValue: t.serviceName}},
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return
	}
	reqCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, t.endpoint, bytes.NewReader(raw))
	if err != nil {
		return
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := t.client.Do(req)
	if err != nil {
		return
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	_ = resp.Body.Close()
}

func randomHex(nBytes int) string {
	buf := make([]byte, nBytes)
	_, _ = rand.Read(buf)
	return hex.EncodeToString(buf)
}
