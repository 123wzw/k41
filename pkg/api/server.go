package api

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"time"

	"github.com/gorilla/mux"
	"github.com/microservice-tracing/pkg/metrics"
)

type Server struct {
	router       *mux.Router
	metrics      *metrics.Metrics
	alertManager *metrics.AlertManager
	httpServer   *http.Server
}

type AlertResponse struct {
	Alerts    []*metrics.Alert `json:"alerts"`
	Count     int             `json:"count"`
	Timestamp time.Time       `json:"timestamp"`
}

type LatencyResponse struct {
	Latencies map[string]map[string]float64 `json:"latencies"`
	Timestamp time.Time                    `json:"timestamp"`
}

type TopologyResponse struct {
	Nodes   []TopologyNode   `json:"nodes"`
	Edges   []TopologyEdge   `json:"edges"`
	Alerts  []*metrics.Alert `json:"alerts"`
}

type TopologyNode struct {
	ID       string  `json:"id"`
	Name     string  `json:"name"`
	P99      float64 `json:"p99"`
	P95      float64 `json:"p95"`
	HasAlert bool    `json:"hasAlert"`
}

type TopologyEdge struct {
	From       string            `json:"from"`
	To         string            `json:"to"`
	AlertLevel metrics.AlertLevel `json:"alertLevel,omitempty"`
	P99        float64           `json:"p99"`
}

func NewServer(metricsAddr string, m *metrics.Metrics, am *metrics.AlertManager) *Server {
	s := &Server{
		router:       mux.NewRouter(),
		metrics:      m,
		alertManager: am,
		httpServer: &http.Server{
			Addr:         metricsAddr,
			Handler:      nil,
			ReadTimeout:  10 * time.Second,
			WriteTimeout: 10 * time.Second,
		},
	}

	s.setupRoutes()
	s.httpServer.Handler = s.router

	return s
}

func (s *Server) setupRoutes() {
	s.router.Handle("/metrics", s.metrics.Handler())

	s.router.HandleFunc("/api/v1/alerts", s.handleAlerts).Methods("GET")
	s.router.HandleFunc("/api/v1/latencies", s.handleLatencies).Methods("GET")
	s.router.HandleFunc("/api/v1/topology", s.handleTopology).Methods("GET")
	s.router.HandleFunc("/api/v1/health", s.handleHealth).Methods("GET")

	s.router.Use(corsMiddleware)
}

func corsMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type")

		if r.Method == "OPTIONS" {
			w.WriteHeader(http.StatusOK)
			return
		}

		next.ServeHTTP(w, r)
	})
}

func (s *Server) handleAlerts(w http.ResponseWriter, r *http.Request) {
	alerts := s.alertManager.GetActiveAlerts()

	response := AlertResponse{
		Alerts:    alerts,
		Count:     len(alerts),
		Timestamp: time.Now(),
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(response)
}

func (s *Server) handleLatencies(w http.ResponseWriter, r *http.Request) {
	latencies := s.metrics.GetAllServiceLatencies()

	response := LatencyResponse{
		Latencies: latencies,
		Timestamp: time.Now(),
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(response)
}

func (s *Server) handleTopology(w http.ResponseWriter, r *http.Request) {
	latencies := s.metrics.GetAllServiceLatencies()
	alerts := s.alertManager.GetActiveAlerts()
	anomalousEdges := s.alertManager.GetAnomalousEdges()

	nodesMap := make(map[string]bool)
	for key := range latencies {
		nodesMap[key] = true
	}

	var nodes []TopologyNode
	for key := range nodesMap {
		lat := latencies[key]
		hasAlert := false
		if _, ok := anomalousEdges[key]; ok {
			hasAlert = true
		}
		nodes = append(nodes, TopologyNode{
			ID:       key,
			Name:     key,
			P99:      lat["p99"],
			P95:      lat["p95"],
			HasAlert: hasAlert,
		})
	}

	var edges []TopologyEdge
	for key, level := range anomalousEdges {
		lat := latencies[key]
		edges = append(edges, TopologyEdge{
			From:       key,
			To:         "all",
			AlertLevel: level,
			P99:        lat["p99"],
		})
	}

	response := TopologyResponse{
		Nodes:  nodes,
		Edges:  edges,
		Alerts: alerts,
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(response)
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]interface{}{
		"status":    "healthy",
		"timestamp": time.Now(),
	})
}

func (s *Server) Start() error {
	log.Printf("API server starting on %s", s.httpServer.Addr)
	log.Printf("Metrics endpoint: http://%s/metrics", s.httpServer.Addr)
	log.Printf("Alerts endpoint: http://%s/api/v1/alerts", s.httpServer.Addr)
	log.Printf("Topology endpoint: http://%s/api/v1/topology", s.httpServer.Addr)
	return s.httpServer.ListenAndServe()
}

func (s *Server) Stop() error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return s.httpServer.Shutdown(ctx)
}
