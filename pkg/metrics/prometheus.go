package metrics

import (
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

var (
	once     sync.Once
	instance *Metrics
)

type Metrics struct {
	requestCount    *prometheus.CounterVec
	latencyHist     *prometheus.HistogramVec
	errorCount      *prometheus.CounterVec
	activeAlerts    prometheus.GaugeFunc
	registry        *prometheus.Registry
	alertManager    *AlertManager
	mu              sync.RWMutex
	serviceLatency  map[string]*LatencyHistogram
}

type LatencyHistogram struct {
	buckets   []float64
	counts    []uint64
	sum       float64
	mu        sync.RWMutex
}

func GetMetrics() *Metrics {
	once.Do(func() {
		instance = &Metrics{
			registry:       prometheus.NewRegistry(),
			serviceLatency: make(map[string]*LatencyHistogram),
		}
		instance.init()
	})
	return instance
}

func (m *Metrics) init() {
	m.requestCount = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Name: "ebpf_tracing_requests_total",
			Help: "Total number of requests processed",
		},
		[]string{"service", "operation", "protocol", "status"},
	)

	m.latencyHist = prometheus.NewHistogramVec(
		prometheus.HistogramOpts{
			Name:    "ebpf_tracing_request_duration_seconds",
			Help:    "Request latency distributions",
			Buckets: prometheus.ExponentialBuckets(0.001, 2, 15),
		},
		[]string{"service", "operation", "protocol"},
	)

	m.errorCount = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Name: "ebpf_tracing_errors_total",
			Help: "Total number of errors",
		},
		[]string{"service", "operation", "error_type"},
	)

	m.registry.MustRegister(m.requestCount)
	m.registry.MustRegister(m.latencyHist)
	m.registry.MustRegister(m.errorCount)
}

func (m *Metrics) SetAlertManager(am *AlertManager) {
	m.alertManager = am
	m.activeAlerts = prometheus.NewGaugeFunc(
		prometheus.GaugeOpts{
			Name: "ebpf_tracing_active_alerts",
			Help: "Number of active alerts",
		},
		func() float64 {
			if am != nil {
				return float64(am.GetActiveAlertCount())
			}
			return 0
		},
	)
	m.registry.MustRegister(m.activeAlerts)
}

func (m *Metrics) RecordRequest(service, operation, protocol string, statusCode int, duration time.Duration) {
	status := "success"
	if statusCode >= 400 {
		status = "error"
	}

	m.requestCount.WithLabelValues(service, operation, protocol, status).Inc()
	m.latencyHist.WithLabelValues(service, operation, protocol).Observe(duration.Seconds())

	if statusCode >= 400 {
		m.errorCount.WithLabelValues(service, operation, fmt.Sprintf("%d", statusCode)).Inc()
	}

	histKey := fmt.Sprintf("%s:%s", service, operation)
	m.mu.Lock()
	if _, ok := m.serviceLatency[histKey]; !ok {
		m.serviceLatency[histKey] = newLatencyHistogram()
	}
	hist := m.serviceLatency[histKey]
	m.mu.Unlock()

	hist.Record(duration.Seconds())
}

func (m *Metrics) GetPercentile(service, operation string, percentile float64) (float64, bool) {
	histKey := fmt.Sprintf("%s:%s", service, operation)
	m.mu.RLock()
	hist, ok := m.serviceLatency[histKey]
	m.mu.RUnlock()
	if !ok {
		return 0, false
	}
	return hist.Percentile(percentile)
}

func (m *Metrics) GetAllServiceLatencies() map[string]map[string]float64 {
	result := make(map[string]map[string]float64)
	m.mu.RLock()
	defer m.mu.RUnlock()

	for key, hist := range m.serviceLatency {
		p99, _ := hist.Percentile(0.99)
		p95, _ := hist.Percentile(0.95)
		p50, _ := hist.Percentile(0.50)
		result[key] = map[string]float64{
			"p99": p99 * 1000,
			"p95": p95 * 1000,
			"p50": p50 * 1000,
		}
	}
	return result
}

func (m *Metrics) Handler() http.Handler {
	return promhttp.HandlerFor(m.registry, promhttp.HandlerOpts{})
}

func newLatencyHistogram() *LatencyHistogram {
	return &LatencyHistogram{
		buckets: prometheus.ExponentialBuckets(0.001, 2, 15),
		counts:  make([]uint64, 15),
	}
}

func (h *LatencyHistogram) Record(value float64) {
	h.mu.Lock()
	defer h.mu.Unlock()

	for i, bucket := range h.buckets {
		if value <= bucket {
			h.counts[i]++
			break
		}
		if i == len(h.buckets)-1 {
			h.counts[i]++
		}
	}
	h.sum += value
}

func (h *LatencyHistogram) Percentile(p float64) (float64, bool) {
	h.mu.RLock()
	defer h.mu.RUnlock()

	var total uint64
	for _, c := range h.counts {
		total += c
	}
	if total == 0 {
		return 0, false
	}

	target := uint64(float64(total) * p)
	var cumulative uint64

	for i, c := range h.counts {
		cumulative += c
		if cumulative >= target {
			if i == 0 {
				return h.buckets[0], true
			}
			prevCount := cumulative - c
			remaining := target - prevCount
			ratio := float64(remaining) / float64(c)
			prevBucket := h.buckets[i-1]
			currBucket := h.buckets[i]
			return prevBucket + (currBucket-prevBucket)*ratio, true
		}
	}

	return h.buckets[len(h.buckets)-1], true
}
