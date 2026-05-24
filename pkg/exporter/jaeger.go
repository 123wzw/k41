package exporter

import (
	"context"
	"fmt"
	"log"
	"sync"
	"sync/atomic"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/exporters/jaeger"
	"go.opentelemetry.io/otel/sdk/resource"
	tracesdk "go.opentelemetry.io/otel/sdk/trace"
	semconv "go.opentelemetry.io/otel/semconv/v1.12.0"
	"go.opentelemetry.io/otel/trace"

	"github.com/microservice-tracing/pkg/metrics"
	"github.com/microservice-tracing/pkg/parser"
)

const (
	DefaultBatchSize   = 512
	DefaultFlushPeriod = 5 * time.Second
	MaxCachedSpans     = 100000
)

type SpanEvent struct {
	TraceID     string
	SpanID      string
	ParentID    string
	ServiceName string
	Operation   string
	Protocol    string
	Method      string
	Path        string
	SrcIP       string
	DstIP       string
	SrcPort     uint16
	DstPort     uint16
	Timestamp   time.Time
	Duration    time.Duration
	IsRequest   bool
	StatusCode  int
	Pid         uint32
	Comm        string
}

type JaegerExporter struct {
	tracer      trace.Tracer
	provider    *tracesdk.TracerProvider
	spanCache   sync.Map
	cacheSize   int32
	serviceName string

	batchChan   chan *SpanEvent
	batchWg     sync.WaitGroup
	shutdownCtx context.Context
	shutdown    context.CancelFunc
}

func NewJaegerExporter(jaegerEndpoint string, serviceName string) (*JaegerExporter, error) {
	exp, err := jaeger.New(
		jaeger.WithCollectorEndpoint(jaeger.WithEndpoint(jaegerEndpoint)),
	)
	if err != nil {
		return nil, fmt.Errorf("failed to create jaeger exporter: %w", err)
	}

	tp := tracesdk.NewTracerProvider(
		tracesdk.WithBatcher(exp,
			tracesdk.WithBatchTimeout(1*time.Second),
			tracesdk.WithMaxExportBatchSize(512),
			tracesdk.WithMaxQueueSize(2048),
		),
		tracesdk.WithResource(resource.NewWithAttributes(
			semconv.SchemaURL,
			semconv.ServiceNameKey.String(serviceName),
			attribute.String("exporter", "ebpf-tracing"),
		)),
	)

	otel.SetTracerProvider(tp)

	ctx, cancel := context.WithCancel(context.Background())

	e := &JaegerExporter{
		tracer:      tp.Tracer("ebpf-tracer"),
		provider:    tp,
		serviceName: serviceName,
		batchChan:   make(chan *SpanEvent, DefaultBatchSize*4),
		shutdownCtx: ctx,
		shutdown:    cancel,
	}

	e.batchWg.Add(1)
	go e.batchWorker()

	return e, nil
}

func (e *JaegerExporter) batchWorker() {
	defer e.batchWg.Done()

	batch := make([]*SpanEvent, 0, DefaultBatchSize)
	ticker := time.NewTicker(DefaultFlushPeriod)
	defer ticker.Stop()

	for {
		select {
		case <-e.shutdownCtx.Done():
			if len(batch) > 0 {
				e.exportBatch(batch)
			}
			return
		case span := <-e.batchChan:
			batch = append(batch, span)
			if len(batch) >= DefaultBatchSize {
				e.exportBatch(batch)
				batch = batch[:0]
			}
		case <-ticker.C:
			if len(batch) > 0 {
				e.exportBatch(batch)
				batch = batch[:0]
			}
		}
	}
}

func (e *JaegerExporter) exportBatch(batch []*SpanEvent) {
	for _, span := range batch {
		e.exportSpanInternal(span)
	}
}

func (e *JaegerExporter) exportSpanInternal(event *SpanEvent) {
	m := metrics.GetMetrics()
	serviceName := event.ServiceName
	if serviceName == "" {
		serviceName = "unknown"
	}
	operation := event.Operation
	if operation == "" {
		operation = event.Path
	}
	m.RecordRequest(serviceName, operation, event.Protocol, event.StatusCode, event.Duration)

	attrs := []attribute.KeyValue{
		attribute.String("protocol", event.Protocol),
		attribute.String("method", event.Method),
		attribute.String("path", event.Path),
		attribute.String("src.ip", event.SrcIP),
		attribute.String("dst.ip", event.DstIP),
		attribute.Int("src.port", int(event.SrcPort)),
		attribute.Int("dst.port", int(event.DstPort)),
		attribute.Int("pid", int(event.Pid)),
		attribute.String("process", event.Comm),
	}

	if event.StatusCode > 0 {
		attrs = append(attrs, attribute.Int("http.status_code", event.StatusCode))
	}

	ctx := context.Background()

	if event.ParentID != "" {
		traceID, err := trace.TraceIDFromHex(event.TraceID)
		if err == nil {
			spanID, err := trace.SpanIDFromHex(event.ParentID)
			if err == nil {
				parentSC := trace.NewSpanContext(trace.SpanContextConfig{
					TraceID:    traceID,
					SpanID:     spanID,
					TraceFlags: trace.FlagsSampled,
				})
				ctx = trace.ContextWithRemoteSpanContext(ctx, parentSC)
			}
		}
	}

	opts := []trace.SpanStartOption{
		trace.WithAttributes(attrs...),
		trace.WithSpanKind(trace.SpanKindInternal),
	}

	if !event.Timestamp.IsZero() {
		opts = append(opts, trace.WithTimestamp(event.Timestamp))
	}

	operationName := event.Operation
	if operationName == "" {
		operationName = fmt.Sprintf("%s %s", event.Method, event.Path)
	}

	_, span := e.tracer.Start(ctx, operationName, opts...)

	if !event.Duration.IsZero() {
		span.End(trace.WithTimestamp(event.Timestamp.Add(event.Duration)))
	} else {
		span.End()
	}
}

func (e *JaegerExporter) ExportSpan(event *SpanEvent) error {
	select {
	case e.batchChan <- event:
		return nil
	default:
		return fmt.Errorf("batch channel full")
	}
}

func (e *JaegerExporter) ProcessTraceContext(traceCtx *parser.TraceContext,
	srcIP, dstIP string, srcPort, dstPort uint16,
	pid uint32, comm string, timestamp time.Time, isSend bool) error {

	cacheKey := fmt.Sprintf("%s-%s", traceCtx.TraceID, traceCtx.SpanID)

	if isSend {
		if atomic.LoadInt32(&e.cacheSize) < MaxCachedSpans {
			e.spanCache.Store(cacheKey, &SpanEvent{
				TraceID:     traceCtx.TraceID,
				SpanID:      traceCtx.SpanID,
				ParentID:    traceCtx.ParentSpanID,
				ServiceName: traceCtx.ServiceName,
				Operation:   traceCtx.Operation,
				Protocol:    string(traceCtx.Protocol),
				Method:      traceCtx.Method,
				Path:        traceCtx.Path,
				SrcIP:       srcIP,
				DstIP:       dstIP,
				SrcPort:     srcPort,
				DstPort:     dstPort,
				Timestamp:   timestamp,
				IsRequest:   true,
				Pid:         pid,
				Comm:        comm,
			})
			atomic.AddInt32(&e.cacheSize, 1)
		}
	} else {
		if existing, ok := e.spanCache.LoadAndDelete(cacheKey); ok {
			atomic.AddInt32(&e.cacheSize, -1)
			if spanEvent, ok := existing.(*SpanEvent); ok {
				spanEvent.Duration = timestamp.Sub(spanEvent.Timestamp)
				spanEvent.StatusCode = traceCtx.StatusCode
				e.ExportSpan(spanEvent)
			}
		} else {
			event := &SpanEvent{
				TraceID:     traceCtx.TraceID,
				SpanID:      traceCtx.SpanID,
				ParentID:    traceCtx.ParentSpanID,
				ServiceName: traceCtx.ServiceName,
				Operation:   traceCtx.Operation,
				Protocol:    string(traceCtx.Protocol),
				Method:      traceCtx.Method,
				Path:        traceCtx.Path,
				SrcIP:       srcIP,
				DstIP:       dstIP,
				SrcPort:     srcPort,
				DstPort:     dstPort,
				Timestamp:   timestamp,
				IsRequest:   false,
				StatusCode:  traceCtx.StatusCode,
				Pid:         pid,
				Comm:        comm,
			}
			e.ExportSpan(event)
		}
	}

	return nil
}

func (e *JaegerExporter) Shutdown(ctx context.Context) error {
	e.shutdown()
	e.batchWg.Wait()
	return e.provider.Shutdown(ctx)
}

func (e *JaegerExporter) CleanOldSpans(maxAge time.Duration) {
	deleted := 0
	now := time.Now()

	e.spanCache.Range(func(key, value interface{}) bool {
		if spanEvent, ok := value.(*SpanEvent); ok {
			if now.Sub(spanEvent.Timestamp) > maxAge {
				e.ExportSpan(spanEvent)
				e.spanCache.Delete(key)
				atomic.AddInt32(&e.cacheSize, -1)
				deleted++
			}
		}
		return true
	})

	if deleted > 0 {
		log.Printf("Cleaned %d old spans from cache", deleted)
	}
}
