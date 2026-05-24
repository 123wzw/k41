package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"runtime"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/microservice-tracing/pkg/api"
	"github.com/microservice-tracing/pkg/ebpf"
	"github.com/microservice-tracing/pkg/exporter"
	"github.com/microservice-tracing/pkg/metrics"
	"github.com/microservice-tracing/pkg/parser"
)

var (
	jaegerEndpoint     = flag.String("jaeger", "http://localhost:14268/api/traces", "Jaeger collector endpoint")
	serviceName        = flag.String("service", "ebpf-tracing-agent", "Service name for Jaeger")
	verbose            = flag.Bool("verbose", false, "Enable verbose logging")
	workerCount        = flag.Int("workers", runtime.NumCPU()*2, "Number of worker goroutines")
	batchSize          = flag.Int("batch", 512, "Batch size for processing events")
	statsInterval      = flag.Int("stats-interval", 10, "Stats print interval in seconds")
	metricsAddr        = flag.String("metrics-addr", ":9090", "Metrics and API server address")
	alertmanagerURL    = flag.String("alertmanager", "http://localhost:9093/api/v2/alerts", "Alertmanager API endpoint")
	p99ThresholdMs     = flag.Float64("p99-threshold", 500.0, "P99 latency threshold in ms")
	p95ThresholdMs     = flag.Float64("p95-threshold", 300.0, "P95 latency threshold in ms")
	alertCheckInterval = flag.Int("alert-interval", 30, "Alert check interval in seconds")
	enableAlerts       = flag.Bool("enable-alerts", true, "Enable anomaly detection and alerts")
)

type WorkerPool struct {
	exporter *exporter.JaegerExporter
	wg       sync.WaitGroup
	jobChan  chan *workerJob
}

type workerJob struct {
	events []*ebpf.Event
}

func NewWorkerPool(exp *exporter.JaegerExporter, numWorkers int, batchSize int) *WorkerPool {
	pool := &WorkerPool{
		exporter: exp,
		jobChan:  make(chan *workerJob, numWorkers*2),
	}

	for i := 0; i < numWorkers; i++ {
		pool.wg.Add(1)
		go pool.worker(i)
	}

	return pool
}

func (p *WorkerPool) worker(id int) {
	defer p.wg.Done()

	if *verbose {
		log.Printf("Worker %d started", id)
	}

	for job := range p.jobChan {
		for _, event := range job.events {
			processEvent(p.exporter, event)
		}
	}
}

func (p *WorkerPool) Submit(events []*ebpf.Event) {
	p.jobChan <- &workerJob{events: events}
}

func (p *WorkerPool) Stop() {
	close(p.jobChan)
	p.wg.Wait()
}

func processEvent(exp *exporter.JaegerExporter, event *ebpf.Event) {
	atomic.AddUint64(&eventCount, 1)

	payload := event.PayloadStr()
	if len(payload) == 0 {
		return
	}

	traceCtx, err := parser.ParsePayload(payload)
	if err != nil {
		atomic.AddUint64(&parseErrors, 1)
		return
	}

	if traceCtx.Protocol == parser.ProtocolHTTP {
		atomic.AddUint64(&httpCount, 1)
	} else if traceCtx.Protocol == parser.ProtocolGRPC {
		atomic.AddUint64(&grpcCount, 1)
	}

	if traceCtx.TraceID == "" {
		return
	}

	atomic.AddUint64(&traceCount, 1)

	isSend := event.Type == ebpf.EventTcpSend
	timestamp := time.Unix(0, int64(event.TimestampNs))

	err = exp.ProcessTraceContext(
		traceCtx,
		event.SrcIP().String(),
		event.DstIP().String(),
		event.Sport,
		event.Dport,
		event.Pid,
		event.CommStr(),
		timestamp,
		isSend,
	)
	if err != nil {
		log.Printf("Failed to process trace context: %v", err)
	}

	if *verbose {
		log.Printf("[%s] trace_id=%s, service=%s, path=%s",
			eventTypeStr(event.Type), traceCtx.TraceID, traceCtx.ServiceName, traceCtx.Path)
	}
}

var (
	eventCount   uint64
	httpCount    uint64
	grpcCount    uint64
	traceCount   uint64
	parseErrors  uint64
	lastDropped  uint64
)

func main() {
	flag.Parse()

	log.Println("Starting eBPF-based microservice tracing agent...")
	log.Printf("Using %d worker goroutines", *workerCount)
	log.Printf("Batch size: %d", *batchSize)

	m := metrics.GetMetrics()
	log.Printf("Metrics initialized")

	var alertManager *metrics.AlertManager
	if *enableAlerts {
		alertConfig := metrics.AlertConfig{
			P99ThresholdMs:     *p99ThresholdMs,
			P95ThresholdMs:     *p95ThresholdMs,
			ErrorRateThreshold: 5.0,
			CheckInterval:      time.Duration(*alertCheckInterval) * time.Second,
		}
		alertManager = metrics.NewAlertManager(alertConfig, *alertmanagerURL, m)
		alertManager.Start()
		log.Printf("Alert manager enabled, P99 threshold: %.2fms, P95 threshold: %.2fms",
			*p99ThresholdMs, *p95ThresholdMs)
	}

	apiServer := api.NewServer(*metricsAddr, m, alertManager)
	go func() {
		if err := apiServer.Start(); err != nil {
			log.Printf("API server stopped: %v", err)
		}
	}()
	defer apiServer.Stop()

	exp, err := exporter.NewJaegerExporter(*jaegerEndpoint, *serviceName)
	if err != nil {
		log.Fatalf("Failed to create Jaeger exporter: %v", err)
	}
	defer exp.Shutdown(context.Background())

	log.Printf("Jaeger exporter initialized with endpoint: %s", *jaegerEndpoint)

	prog, err := ebpf.LoadTracingProgram()
	if err != nil {
		log.Fatalf("Failed to load eBPF program: %v", err)
	}
	defer prog.Close()

	log.Println("eBPF tracing program loaded successfully")

	pool := NewWorkerPool(exp, *workerCount, *batchSize)
	defer pool.Stop()

	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM)

	statsTicker := time.NewTicker(time.Duration(*statsInterval) * time.Second)
	defer statsTicker.Stop()

	cleanupTicker := time.NewTicker(30 * time.Second)
	defer cleanupTicker.Stop()

	log.Println("Agent started. Listening for TCP events...")

	startTime := time.Now()

	for {
		select {
		case <-sig:
			log.Println("\nReceived shutdown signal")
			if alertManager != nil {
				alertManager.Stop()
			}
			printStats(prog, startTime)
			return

		case <-statsTicker.C:
			printStats(prog, startTime)
			if alertManager != nil {
				alerts := alertManager.GetActiveAlerts()
				if len(alerts) > 0 {
					log.Printf("Active alerts: %d", len(alerts))
					for _, alert := range alerts {
						log.Printf("  [%s] %s: %.2fms", alert.Level, alert.Service, alert.Value)
					}
				}
			}

		case <-cleanupTicker.C:
			exp.CleanOldSpans(60 * time.Second)

		default:
			events, err := prog.ReadBatch(*batchSize)
			if err != nil {
				continue
			}

			if len(events) > 0 {
				pool.Submit(events)
			}
		}
	}
}

func printStats(prog *ebpf.TracingProg, startTime time.Time) {
	stats, err := prog.GetStats()
	if err != nil {
		log.Printf("Failed to get eBPF stats: %v", err)
		return
	}

	elapsed := time.Since(startTime).Seconds()
	eps := float64(atomic.LoadUint64(&eventCount)) / elapsed
	droppedDelta := stats.RingbufDropped - lastDropped
	lastDropped = stats.RingbufDropped

	log.Printf("┌─────────────────────────────────────────────────────────────┐")
	log.Printf("│                    Performance Statistics                   │")
	log.Printf("├─────────────────────────────────────────────────────────────┤")
	log.Printf("│ Uptime:                    %6.1f seconds                   │", elapsed)
	log.Printf("│ Events/sec:                %10.0f eps                       │", eps)
	log.Printf("├─────────────────────────────────────────────────────────────┤")
	log.Printf("│ Kernel Total Events:       %12d                       │", stats.TotalEvents)
	log.Printf("│ Kernel Filtered Events:    %12d (HTTP/gRPC)           │", stats.FilteredEvents)
	log.Printf("│ Kernel Ringbuf Dropped:    %12d                       │", stats.RingbufDropped)
	log.Printf("│ Kernel Drop Rate:          %12.2f %%                     │",
		float64(stats.RingbufDropped)*100/float64(stats.TotalEvents+1))
	log.Printf("│ New Dropped (interval):    %12d                       │", droppedDelta)
	log.Printf("├─────────────────────────────────────────────────────────────┤")
	log.Printf("│ User Events Processed:     %12d                       │", atomic.LoadUint64(&eventCount))
	log.Printf("│ HTTP Requests:             %12d                       │", atomic.LoadUint64(&httpCount))
	log.Printf("│ gRPC Requests:             %12d                       │", atomic.LoadUint64(&grpcCount))
	log.Printf("│ Traces Extracted:          %12d                       │", atomic.LoadUint64(&traceCount))
	log.Printf("│ Parse Errors:              %12d                       │", atomic.LoadUint64(&parseErrors))
	log.Printf("└─────────────────────────────────────────────────────────────┘")
}

func eventTypeStr(typ uint8) string {
	switch typ {
	case ebpf.EventTcpSend:
		return "SEND"
	case ebpf.EventTcpRecv:
		return "RECV"
	default:
		return fmt.Sprintf("UNKNOWN(%d)", typ)
	}
}
