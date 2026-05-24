package parser

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"regexp"
	"strings"
)

type ProtocolType string

const (
	ProtocolHTTP  ProtocolType = "http"
	ProtocolGRPC  ProtocolType = "grpc"
	ProtocolOther ProtocolType = "other"
)

type TraceContext struct {
	TraceID      string
	SpanID       string
	ParentSpanID string
	ServiceName  string
	Operation    string
	Protocol     ProtocolType
	Method       string
	Path         string
	StatusCode   int
	Headers      map[string]string
}

var traceHeaders = []string{
	"x-b3-traceid",
	"x-request-id",
	"traceparent",
	"uber-trace-id",
	"grpc-trace-bin",
}

func DetectProtocol(payload string) ProtocolType {
	payload = strings.ToLower(payload)
	
	if strings.HasPrefix(payload, "grpc-") || 
	   strings.Contains(payload, "application/grpc") ||
	   strings.HasPrefix(payload, "pr") {
		return ProtocolGRPC
	}
	
	if strings.HasPrefix(payload, "get ") || 
	   strings.HasPrefix(payload, "post ") || 
	   strings.HasPrefix(payload, "put ") || 
	   strings.HasPrefix(payload, "delete ") ||
	   strings.HasPrefix(payload, "patch ") ||
	   strings.HasPrefix(payload, "head ") ||
	   strings.HasPrefix(payload, "options ") ||
	   strings.HasPrefix(payload, "http/") {
		return ProtocolHTTP
	}
	
	return ProtocolOther
}

func ParseHTTPPayload(payload string) (*TraceContext, error) {
	ctx := &TraceContext{
		Protocol: ProtocolHTTP,
		Headers:  make(map[string]string),
	}

	lines := strings.Split(payload, "\r\n")
	if len(lines) == 0 {
		return nil, fmt.Errorf("empty payload")
	}

	requestLine := lines[0]
	parts := strings.Fields(requestLine)
	
	if len(parts) >= 2 {
		if isHTTPMethod(parts[0]) {
			ctx.Method = parts[0]
			ctx.Path = parts[1]
		} else if strings.HasPrefix(parts[0], "HTTP/") && len(parts) >= 2 {
			if code, err := fmt.Sscanf(parts[1], "%d", &ctx.StatusCode); err == nil && code == 1 {
			}
		}
	}

	for i := 1; i < len(lines); i++ {
		line := lines[i]
		if line == "" {
			break
		}
		
		colonIdx := strings.Index(line, ":")
		if colonIdx > 0 {
			key := strings.TrimSpace(strings.ToLower(line[:colonIdx]))
			value := strings.TrimSpace(line[colonIdx+1:])
			ctx.Headers[key] = value
		}
	}

	extractTraceIDs(ctx)
	guessServiceName(ctx)

	return ctx, nil
}

func ParseGRPCPayload(payload []byte) (*TraceContext, error) {
	ctx := &TraceContext{
		Protocol: ProtocolGRPC,
		Headers:  make(map[string]string),
	}

	if len(payload) < 5 {
		return nil, fmt.Errorf("payload too small for gRPC")
	}

	compressed := payload[0]
	length := binary.BigEndian.Uint32(payload[1:5])
	
	_ = compressed
	_ = length

	if len(payload) >= 12 {
		grpcTraceBin := payload[5:min(5+18, len(payload))]
		if len(grpcTraceBin) >= 18 {
			ctx.TraceID = fmt.Sprintf("%x", grpcTraceBin[1:17])
			if len(grpcTraceBin) >= 25 {
				ctx.SpanID = fmt.Sprintf("%x", grpcTraceBin[18:26])
			}
		}
	}

	payloadStr := string(payload)
	if idx := strings.Index(payloadStr, "/"); idx > 0 {
		rest := payloadStr[idx:]
		if endIdx := strings.Index(rest, "\x00"); endIdx > 0 {
			ctx.Path = rest[:endIdx]
			parts := strings.Split(ctx.Path, "/")
			if len(parts) >= 3 {
				ctx.ServiceName = parts[1]
				ctx.Operation = parts[2]
			}
		}
	}

	return ctx, nil
}

func extractTraceIDs(ctx *TraceContext) {
	for header, value := range ctx.Headers {
		switch header {
		case "x-b3-traceid":
			ctx.TraceID = value
		case "x-b3-spanid":
			ctx.SpanID = value
		case "x-b3-parentspanid":
			ctx.ParentSpanID = value
		case "uber-trace-id":
			parts := strings.Split(value, ":")
			if len(parts) >= 1 {
				ctx.TraceID = parts[0]
			}
			if len(parts) >= 2 {
				ctx.SpanID = parts[1]
			}
			if len(parts) >= 3 {
				ctx.ParentSpanID = parts[2]
			}
		case "traceparent":
			parts := strings.Split(value, "-")
			if len(parts) >= 2 {
				ctx.TraceID = parts[1]
			}
			if len(parts) >= 3 {
				ctx.SpanID = parts[2]
			}
		}
	}

	if ctx.TraceID == "" {
		for header, value := range ctx.Headers {
			if strings.Contains(header, "trace") || strings.Contains(header, "request-id") {
				if isValidTraceID(value) {
					ctx.TraceID = value
					break
				}
			}
		}
	}
}

func guessServiceName(ctx *TraceContext) {
	if host, ok := ctx.Headers["host"]; ok {
		if strings.Contains(host, ":") {
			host = strings.Split(host, ":")[0]
		}
		ctx.ServiceName = host
	}
	
	if ctx.Path != "" {
		if strings.HasPrefix(ctx.Path, "/api/") {
			parts := strings.Split(ctx.Path, "/")
			if len(parts) >= 3 {
				ctx.Operation = parts[2]
			}
		} else {
			ctx.Operation = ctx.Path
		}
	}
}

func isHTTPMethod(method string) bool {
	methods := []string{"GET", "POST", "PUT", "DELETE", "PATCH", "HEAD", "OPTIONS", "CONNECT", "TRACE"}
	for _, m := range methods {
		if strings.ToUpper(method) == m {
			return true
		}
	}
	return false
}

func isValidTraceID(id string) bool {
	match, _ := regexp.MatchString(`^[0-9a-fA-F]{16,32}$`, id)
	return match || len(id) > 10
}

func ParsePayload(payload string) (*TraceContext, error) {
	protocol := DetectProtocol(payload)
	
	switch protocol {
	case ProtocolHTTP:
		return ParseHTTPPayload(payload)
	case ProtocolGRPC:
		return ParseGRPCPayload([]byte(payload))
	default:
		return &TraceContext{
			Protocol: ProtocolOther,
			Headers:  make(map[string]string),
		}, nil
	}
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func BytesContainsHTTP(payload []byte) bool {
	if len(payload) < 4 {
		return false
	}
	headers := [][]byte{
		[]byte("GET "),
		[]byte("POST "),
		[]byte("PUT "),
		[]byte("DELETE "),
		[]byte("HTTP/"),
		[]byte("Host:"),
		[]byte("User-Agent:"),
	}
	for _, h := range headers {
		if bytes.HasPrefix(payload, h) || bytes.Contains(payload, h) {
			return true
		}
	}
	return false
}
