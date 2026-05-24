package metrics

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"sync"
	"time"
)

type AlertLevel string

const (
	AlertLevelWarning AlertLevel = "warning"
	AlertLevelCritical AlertLevel = "critical"
)

type Alert struct {
	ID          string            `json:"-"`
	Service     string            `json:"service"`
	Operation   string            `json:"operation"`
	Level       AlertLevel        `json:"level"`
	Message     string            `json:"message"`
	Metric      string            `json:"metric"`
	Value       float64         `json:"value"`
	Threshold   float64         `json:"threshold"`
	Labels      map[string]string `json:"labels,omitempty"`
	StartTime   time.Time         `json:"start_time"`
	LastUpdate  time.Time         `json:"last_update"`
}

type AlertConfig struct {
	P99ThresholdMs     float64
	P95ThresholdMs float64
	ErrorRateThreshold float64
	CheckInterval time.Duration
}

type AlertManager struct {
	config       AlertConfig
	alerts       map[string]*Alert
	mu           sync.RWMutex
	alertmanagerURL string
	metrics      *Metrics
	stopChan     chan struct{}
	wg           sync.WaitGroup
}

type AlertmanagerAlert struct {
	Labels       map[string]string `json:"labels"`
	Annotations  map[string]string `json:"annotations"`
	StartsAt     string            `json:"startsAt"`
	EndsAt       string            `json:"endsAt,omitempty"`
}

func NewAlertManager(config AlertConfig, alertmanagerURL string, metrics *Metrics) *AlertManager {
	am := &AlertManager{
		config:       config,
		alerts:       make(map[string]*Alert),
		alertmanagerURL: alertmanagerURL,
		metrics:      metrics,
		stopChan:     make(chan struct{}),
	}
	metrics.SetAlertManager(am)
	return am
}

func (am *AlertManager) Start() {
	am.wg.Add(1)
	go am.checkLoop()
	log.Printf("Alert manager started, check interval: %v", am.config.CheckInterval)
}

func (am *AlertManager) Stop() {
	close(am.stopChan)
	am.wg.Wait()
}

func (am *AlertManager) checkLoop() {
	defer am.wg.Done()

	ticker := time.NewTicker(am.config.CheckInterval)
	defer ticker.Stop()

	for {
		select {
		case <-am.stopChan:
			return
		case <-ticker.C:
			am.checkAlerts()
		}
	}
}

func (am *AlertManager) checkAlerts() {
	latencies := am.metrics.GetAllServiceLatencies()

	for key, lat := range latencies {
		service := key
		operation := "all"

		am.checkP99Latency(service, operation, lat["p99"])
		am.checkP95Latency(service, operation, lat["p95"])
	}

	am.resolveStaleAlerts()
}

func (am *AlertManager) checkP99Latency(service, operation string, p99Ms float64) {
	alertID := fmt.Sprintf("p99_latency:%s:%s", service, operation)

	if p99Ms > am.config.P99ThresholdMs {
		level := AlertLevelWarning
		if p99Ms > am.config.P99ThresholdMs*2 {
			level = AlertLevelCritical
		}

		alert := &Alert{
			ID:         alertID,
			Service:    service,
			Operation:  operation,
			Level:      level,
			Message:    fmt.Sprintf("P99 latency %.2fms exceeds threshold %.2fms", p99Ms, am.config.P99ThresholdMs),
			Metric:     "p99_latency",
			Value:      p99Ms,
			Threshold:  am.config.P99ThresholdMs,
			Labels: map[string]string{
				"service":   service,
				"operation": operation,
				"alertname": "HighP99Latency",
				"severity":  string(level),
			},
			StartTime:  time.Now(),
			LastUpdate: time.Now(),
		}

		am.triggerAlert(alert)
	} else {
		am.resolveAlert(alertID)
	}
}

func (am *AlertManager) checkP95Latency(service, operation string, p95Ms float64) {
	alertID := fmt.Sprintf("p95_latency:%s:%s", service, operation)

	if p95Ms > am.config.P95ThresholdMs {
		alert := &Alert{
			ID:         alertID,
			Service:    service,
			Operation:  operation,
			Level:      AlertLevelWarning,
			Message:    fmt.Sprintf("P95 latency %.2fms exceeds threshold %.2fms", p95Ms, am.config.P95ThresholdMs),
			Metric:     "p95_latency",
			Value:      p95Ms,
			Threshold:  am.config.P95ThresholdMs,
			Labels: map[string]string{
				"service":   service,
				"operation": operation,
				"alertname": "HighP95Latency",
				"severity":  "warning",
			},
			StartTime:  time.Now(),
			LastUpdate: time.Now(),
		}

		am.triggerAlert(alert)
	} else {
		am.resolveAlert(alertID)
	}
}

func (am *AlertManager) triggerAlert(alert *Alert) {
	am.mu.Lock()
	defer am.mu.Unlock()

	existing, exists := am.alerts[alert.ID]
	if exists {
		existing.LastUpdate = time.Now()
		if existing.Level != alert.Level {
			existing.Level = alert.Level
			existing.Message = alert.Message
			existing.Value = alert.Value
			existing.Labels["severity"] = string(alert.Level)
			am.sendToAlertmanager(existing, false)
		}
	} else {
		am.alerts[alert.ID] = alert
		am.sendToAlertmanager(alert, false)
		log.Printf("ALERT %s: %s", alert.Level, alert.Message)
	}
}

func (am *AlertManager) resolveAlert(alertID string) {
	am.mu.Lock()
	defer am.mu.Unlock()

	if alert, exists := am.alerts[alertID]; exists {
		am.sendToAlertmanager(alert, true)
		delete(am.alerts, alertID)
		log.Printf("RESOLVED: %s", alert.Message)
	}
}

func (am *AlertManager) resolveStaleAlerts() {
	am.mu.Lock()
	defer am.mu.Unlock()

	now := time.Now()
	for id, alert := range am.alerts {
		if now.Sub(alert.LastUpdate) > 5*time.Minute {
			am.sendToAlertmanager(alert, true)
			delete(am.alerts, id)
		}
	}
}

func (am *AlertManager) sendToAlertmanager(alert *Alert, resolved bool) {
	if am.alertmanagerURL == "" {
		return
	}

	amAlert := AlertmanagerAlert{
		Labels:      alert.Labels,
		Annotations: map[string]string{
			"summary":     alert.Message,
			"description": fmt.Sprintf("Service: %s, Operation: %s, Value: %.2fms, Threshold: %.2fms",
				alert.Service, alert.Operation, alert.Value, alert.Threshold),
		},
		StartsAt: alert.StartTime.Format(time.RFC3339),
	}

	if resolved {
		amAlert.Annotations["summary"] = "RESOLVED: " + alert.Message
		amAlert.EndsAt = time.Now().Format(time.RFC3339)
	}

	alerts := []AlertmanagerAlert{amAlert}
	payload, err := json.Marshal(alerts)
	if err != nil {
		log.Printf("Failed to marshal alert: %v", err)
		return
	}

	resp, err := http.Post(am.alertmanagerURL, "application/json", bytes.NewBuffer(payload))
	if err != nil {
		log.Printf("Failed to send alert to Alertmanager: %v", err)
		return
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		log.Printf("Alertmanager returned status: %d", resp.StatusCode)
	}
}

func (am *AlertManager) GetActiveAlerts() []*Alert {
	am.mu.RLock()
	defer am.mu.RUnlock()

	alerts := make([]*Alert, 0, len(am.alerts))
	for _, alert := range am.alerts {
		alerts = append(alerts, alert)
	}
	return alerts
}

func (am *AlertManager) GetActiveAlertCount() int {
	am.mu.RLock()
	defer am.mu.RUnlock()
	return len(am.alerts)
}

func (am *AlertManager) GetAnomalousEdges() map[string]AlertLevel {
	am.mu.RLock()
	defer am.mu.RUnlock()

	edges := make(map[string]AlertLevel)
	for _, alert := range am.alerts {
		key := fmt.Sprintf("%s:%s", alert.Service, alert.Operation)
		edges[key] = alert.Level
	}
	return edges
}
