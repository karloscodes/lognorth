package http

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"strings"
	"time"

	"github.com/karloscodes/cartridge"
	"google.golang.org/protobuf/proto"
	"gorm.io/gorm"

	collectorlogs "go.opentelemetry.io/proto/otlp/collector/logs/v1"
	commonpb "go.opentelemetry.io/proto/otlp/common/v1"
	logspb "go.opentelemetry.io/proto/otlp/logs/v1"
	resourcepb "go.opentelemetry.io/proto/otlp/resource/v1"

	"lognorth/internal/apikeys"
	"lognorth/internal/events"
)

// OtelIngestAction handles POST /v1/logs
// Accepts OTLP HTTP/protobuf log exports (the default for all OTel SDKs).
func OtelIngestAction(ctx *cartridge.Context) error {
	validatedKey, body, answered, err := otelExport(ctx)
	if answered {
		return err
	}

	// Decode protobuf
	var req collectorlogs.ExportLogsServiceRequest
	if err := proto.Unmarshal(body, &req); err != nil {
		return ctx.Status(http.StatusBadRequest).JSON(cartridge.Map{
			"error": "Invalid OTLP protobuf",
		})
	}

	if countLogRecords(&req) > maxOtelRecordsPerRequest {
		return ctx.Status(http.StatusRequestEntityTooLarge).JSON(cartridge.Map{
			"error": fmt.Sprintf("at most %d log records per request", maxOtelRecordsPerRequest),
		})
	}

	var toStore []*events.IngestedEvent
	storedBytes := 0

	for _, rl := range req.GetResourceLogs() {
		resourceAttrs := flattenProtoAttributes(rl.GetResource())

		for _, sl := range rl.GetScopeLogs() {
			for _, lr := range sl.GetLogRecords() {
				ingested := convertProtoLogRecord(lr, resourceAttrs, validatedKey.ID)
				if ingested == nil {
					continue
				}
				// Every record repeats the resource attributes, so a small
				// request can ask for far more bytes than it carries.
				storedBytes += len(ingested.Message) + len(ingested.Context)
				if storedBytes > maxOtelStoredBytes {
					return rejectBody(ctx, errBodyTooLarge)
				}
				toStore = append(toStore, ingested)
			}
		}
	}

	// On a failed write, say so: OTel exporters retry on 503 and honor
	// Retry-After.
	if len(toStore) > 0 {
		err = ctx.WriteTx(func(tx *gorm.DB) error {
			if err := events.CreateIngested(tx, toStore); err != nil {
				return err
			}
			return apikeys.TouchLastUsed(tx, validatedKey)
		})
	}
	if err != nil {
		ctx.Logger.Error("Failed to store OTel events", "error", err)
		return retryLater(ctx)
	}

	return ctx.Status(http.StatusOK).JSON(cartridge.Map{"created": len(toStore)})
}

// otelExport checks the app key of an OTLP export and reads its body. The key
// comes in the Authorization header (OTEL_EXPORTER_OTLP_HEADERS). When
// answered is true, it has answered the request, and err is what the handler
// returns.
func otelExport(ctx *cartridge.Context) (key *apikeys.APIKey, body []byte, answered bool, err error) {
	apiKey := strings.TrimPrefix(ctx.Get("Authorization"), "Bearer ")
	if apiKey == "" {
		return nil, nil, true, ctx.Status(http.StatusUnauthorized).JSON(cartridge.Map{
			"error": "API key required",
		})
	}

	key, err = apikeys.ValidateAppKey(ctx.DB(), apiKey)
	if err != nil {
		return nil, nil, true, ctx.Status(http.StatusUnauthorized).JSON(cartridge.Map{
			"error": "Invalid API key",
		})
	}

	body, err = ingestBody(ctx)
	if err != nil {
		return nil, nil, true, rejectBody(ctx, err)
	}
	return key, body, false, nil
}

// maxOtelRecordsPerRequest sits above the OpenTelemetry Collector's default
// batch of 8192, so a stock exporter never hits it.
const maxOtelRecordsPerRequest = 10000

// maxOtelStoredBytes caps the messages and contexts one request stores.
const maxOtelStoredBytes = 4 * maxInflatedBody

func countLogRecords(req *collectorlogs.ExportLogsServiceRequest) int {
	n := 0
	for _, rl := range req.GetResourceLogs() {
		for _, sl := range rl.GetScopeLogs() {
			n += len(sl.GetLogRecords())
		}
	}
	return n
}

// OtelSinkAction handles POST /v1/traces and /v1/metrics
// Accepts the request and discards it. Returns 200 so OTel SDKs don't error.
func OtelSinkAction(ctx *cartridge.Context) error {
	return ctx.Status(http.StatusOK).JSON(cartridge.Map{})
}

// convertProtoLogRecord transforms an OTLP protobuf LogRecord into an IngestedEvent.
func convertProtoLogRecord(lr *logspb.LogRecord, resourceAttrs map[string]any, apiKeyID uint) *events.IngestedEvent {
	// Extract message from body
	message := unwrapAnyValue(lr.GetBody())
	msgStr, ok := message.(string)
	if !ok || msgStr == "" {
		return nil
	}

	// Timestamp: prefer time_unix_nano, fall back to observed_time_unix_nano
	var timestamp time.Time
	if lr.GetTimeUnixNano() > 0 {
		timestamp = time.Unix(0, int64(lr.GetTimeUnixNano()))
	} else if lr.GetObservedTimeUnixNano() > 0 {
		timestamp = time.Unix(0, int64(lr.GetObservedTimeUnixNano()))
	} else {
		timestamp = time.Now()
	}

	// Build context: resource attributes first, then log attributes (log wins)
	context := make(map[string]any, len(resourceAttrs)+len(lr.GetAttributes()))
	maps.Copy(context, resourceAttrs)
	for _, kv := range lr.GetAttributes() {
		context[kv.GetKey()] = unwrapAnyValue(kv.GetValue())
	}

	// Map OTel semantic conventions for errors
	mapErrorAttribute(context, "exception.message", "error")
	mapErrorAttribute(context, "error.message", "error")
	mapErrorAttribute(context, "exception.type", "error_class")
	mapErrorAttribute(context, "error.type", "error_class")
	mapErrorAttribute(context, "exception.stacktrace", "stack_trace")

	// Error detection: an ERROR severity or above, or the shared context rule
	isError := lr.GetSeverityNumber() >= logspb.SeverityNumber_SEVERITY_NUMBER_ERROR || events.IsErrorContext(context)

	contextJSON, err := json.Marshal(context)
	if err != nil {
		contextJSON = []byte("{}")
	}

	// TraceID: 16 bytes → hex string, strip all-zeros
	traceID := ""
	if len(lr.GetTraceId()) > 0 {
		traceID = hex.EncodeToString(lr.GetTraceId())
		if isAllZeros(traceID) {
			traceID = ""
		}
	}

	return &events.IngestedEvent{
		APIKeyID:  apiKeyID,
		Message:   msgStr,
		TraceID:   traceID,
		IsError:   isError,
		Context:   string(contextJSON),
		Timestamp: timestamp,
	}
}

// flattenProtoAttributes extracts resource attributes into a plain map.
func flattenProtoAttributes(resource *resourcepb.Resource) map[string]any {
	if resource == nil {
		return nil
	}
	m := make(map[string]any, len(resource.GetAttributes()))
	for _, kv := range resource.GetAttributes() {
		m[kv.GetKey()] = unwrapAnyValue(kv.GetValue())
	}
	return m
}

// unwrapAnyValue extracts a plain Go value from an OTel protobuf AnyValue.
func unwrapAnyValue(v *commonpb.AnyValue) any {
	if v == nil {
		return nil
	}
	switch val := v.GetValue().(type) {
	case *commonpb.AnyValue_StringValue:
		return val.StringValue
	case *commonpb.AnyValue_IntValue:
		return val.IntValue
	case *commonpb.AnyValue_BoolValue:
		return val.BoolValue
	case *commonpb.AnyValue_DoubleValue:
		return val.DoubleValue
	case *commonpb.AnyValue_ArrayValue:
		out := make([]any, len(val.ArrayValue.GetValues()))
		for i, av := range val.ArrayValue.GetValues() {
			out[i] = unwrapAnyValue(av)
		}
		return out
	case *commonpb.AnyValue_KvlistValue:
		out := make(map[string]any, len(val.KvlistValue.GetValues()))
		for _, kv := range val.KvlistValue.GetValues() {
			out[kv.GetKey()] = unwrapAnyValue(kv.GetValue())
		}
		return out
	case *commonpb.AnyValue_BytesValue:
		return val.BytesValue
	default:
		return nil
	}
}

// mapErrorAttribute copies an OTel semantic convention key to a LogNorth context key.
// Only copies if the source exists and the target doesn't (don't overwrite).
func mapErrorAttribute(context map[string]any, otelKey, lognorthKey string) {
	if v, ok := context[otelKey]; ok && v != nil && v != "" {
		if _, exists := context[lognorthKey]; !exists {
			context[lognorthKey] = v
		}
	}
}

func isAllZeros(s string) bool {
	for _, c := range s {
		if c != '0' {
			return false
		}
	}
	return len(s) > 0
}
