module github.com/microservice-tracing

go 1.21

require (
	github.com/cilium/ebpf v0.12.0
	github.com/gorilla/mux v1.8.0
	github.com/prometheus/client_golang v1.17.0
	github.com/uber/jaeger-client-go v2.30.0
	go.opentelemetry.io/otel v1.19.0
	go.opentelemetry.io/otel/exporters/jaeger v1.17.0
	go.opentelemetry.io/otel/sdk v1.19.0
	go.opentelemetry.io/otel/trace v1.19.0
)
