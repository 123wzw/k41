.PHONY: all build build-bpf build-agent build-frontend clean run run-jaeger run-frontend generate-bpf

CLANG ?= clang
CFLAGS := -O2 -g -Wall -Werror $(CFLAGS)

all: build

generate-bpf:
	cd pkg/ebpf && go generate ./...

build-bpf:
	@echo "Building eBPF program..."
	$(CLANG) $(CFLAGS) -target bpf -D__TARGET_ARCH_x86_64 \
		-I/usr/include/x86_64-linux-gnu \
		-I include \
		-c bpf/tracing.bpf.c \
		-o bpf/tracing_bpfel.o

build-agent:
	@echo "Building Go agent..."
	go build -ldflags "-s -w" -o bin/agent ./cmd/agent

build-frontend:
	@echo "Building React frontend..."
	cd frontend && npm install && npm run build

build: build-bpf build-agent build-frontend
	@echo "Build complete!"

clean:
	rm -rf bin/
	rm -f bpf/*.o
	rm -f pkg/ebpf/bpf_*.go
	cd frontend && rm -rf node_modules build

run-agent:
	sudo ./bin/agent -verbose

run-jaeger:
	docker run -d --name jaeger \
		-e COLLECTOR_ZIPKIN_HOST_PORT=:9411 \
		-p 5775:5775/udp \
		-p 6831:6831/udp \
		-p 6832:6832/udp \
		-p 5778:5778 \
		-p 16686:16686 \
		-p 14268:14268 \
		-p 14250:14250 \
		-p 9411:9411 \
		jaegertracing/all-in-one:latest

run-frontend:
	cd frontend && npm start

run-prometheus:
	docker run -d --name prometheus \
		-p 9090:9090 \
		-v $(shell pwd)/deploy/prometheus.yml:/etc/prometheus/prometheus.yml \
		prom/prometheus:latest

run-alertmanager:
	docker run -d --name alertmanager \
		-p 9093:9093 \
		-v $(shell pwd)/deploy/alertmanager.yml:/etc/alertmanager/alertmanager.yml \
		prom/alertmanager:latest

stop-jaeger:
	docker stop jaeger && docker rm jaeger

stop-prometheus:
	docker stop prometheus && docker rm prometheus

stop-alertmanager:
	docker stop alertmanager && docker rm alertmanager

stop-all:
	docker stop jaeger prometheus alertmanager 2>/dev/null; docker rm jaeger prometheus alertmanager 2>/dev/null || true

install-deps:
	sudo apt-get update && sudo apt-get install -y \
		clang \
		llvm \
		libbpf-dev \
		gcc-multilib \
		linux-headers-$(shell uname -r)
	go install github.com/cilium/ebpf/cmd/bpf2go@latest

test:
	go test -v ./...

help:
	@echo "Available targets:"
	@echo "  all              - Build everything (default)"
	@echo "  generate-bpf     - Generate Go bindings for eBPF program"
	@echo "  build-bpf        - Build eBPF program only"
	@echo "  build-agent      - Build Go agent only"
	@echo "  build-frontend   - Build React frontend only"
	@echo "  build            - Build all components"
	@echo "  clean            - Clean build artifacts"
	@echo "  run-agent        - Run the tracing agent (requires sudo)"
	@echo "  run-jaeger       - Start Jaeger all-in-one container"
	@echo "  run-frontend     - Start React development server"
	@echo "  stop-jaeger      - Stop and remove Jaeger container"
	@echo "  install-deps     - Install system dependencies"
	@echo "  test             - Run tests"
	@echo "  help             - Show this help message"
