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

	collectortrace "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	tracepb "go.opentelemetry.io/proto/otlp/trace/v1"

	"lognorth/internal/apikeys"
	"lognorth/internal/config"
	"lognorth/internal/events"
)

// OtelTracesAction handles POST /otel/v1/traces. It keeps the spans of agents
// (the spans with gen_ai.* attributes) as events, and drops the rest. While
// LOGNORTH_AGENTS is off it drops every span, as it always did.
func OtelTracesAction(ctx *cartridge.Context) error {
	if !config.AgentsOn() {
		return OtelSinkAction(ctx)
	}

	validatedKey, body, answered, err := otelExport(ctx)
	if answered {
		return err
	}

	var req collectortrace.ExportTraceServiceRequest
	if err := proto.Unmarshal(body, &req); err != nil {
		return ctx.Status(http.StatusBadRequest).JSON(cartridge.Map{
			"error": "Invalid OTLP protobuf",
		})
	}

	if countSpans(&req) > maxOtelRecordsPerRequest {
		return ctx.Status(http.StatusRequestEntityTooLarge).JSON(cartridge.Map{
			"error": fmt.Sprintf("at most %d spans per request", maxOtelRecordsPerRequest),
		})
	}

	var toStore []*events.IngestedEvent
	storedBytes := 0
	for _, rs := range req.GetResourceSpans() {
		resourceAttrs := flattenProtoAttributes(rs.GetResource())
		for _, ss := range rs.GetScopeSpans() {
			for _, span := range ss.GetSpans() {
				ingested := convertAgentSpan(span, resourceAttrs, validatedKey.ID)
				if ingested == nil {
					continue
				}
				storedBytes += len(ingested.Message) + len(ingested.Context)
				if storedBytes > maxOtelStoredBytes {
					return rejectBody(ctx, errBodyTooLarge)
				}
				toStore = append(toStore, ingested)
			}
		}
	}

	if len(toStore) > 0 {
		err = ctx.WriteTx(func(tx *gorm.DB) error {
			if err := events.CreateIngested(tx, toStore); err != nil {
				return err
			}
			return apikeys.TouchLastUsed(tx, validatedKey)
		})
	}
	if err != nil {
		ctx.Logger.Error("Failed to store OTel spans", "error", err)
		return retryLater(ctx)
	}

	return ctx.Status(http.StatusOK).JSON(cartridge.Map{"created": len(toStore)})
}

func countSpans(req *collectortrace.ExportTraceServiceRequest) int {
	n := 0
	for _, rs := range req.GetResourceSpans() {
		for _, ss := range rs.GetScopeSpans() {
			n += len(ss.GetSpans())
		}
	}
	return n
}

// convertAgentSpan turns a span of an agent into an event: a model call
// ("chat claude-sonnet-5-5"), a tool call ("execute_tool lookup_order"), or a
// run ("invoke_agent refund-bot"). The span name is the operation, so each
// one is an endpoint. A span without gen_ai.* attributes returns nil.
func convertAgentSpan(span *tracepb.Span, resourceAttrs map[string]any, apiKeyID uint) *events.IngestedEvent {
	if span.GetName() == "" || !hasAgentAttributes(span) {
		return nil
	}

	context := make(map[string]any, len(resourceAttrs)+len(span.GetAttributes())+1)
	maps.Copy(context, resourceAttrs)
	for _, kv := range span.GetAttributes() {
		if !isAgentContent(kv.GetKey()) {
			context[kv.GetKey()] = unwrapAnyValue(kv.GetValue())
		}
	}
	context["operation"] = span.GetName()

	failed := span.GetStatus().GetCode() == tracepb.Status_STATUS_CODE_ERROR
	if failed {
		addSpanError(context, span)
	}
	mapErrorAttribute(context, "exception.type", "error_class")
	mapErrorAttribute(context, "error.type", "error_class")
	mapErrorAttribute(context, "exception.stacktrace", "stack_trace")
	isError := failed || events.IsErrorContext(context)

	message := span.GetName()
	if isError {
		message += " failed"
	}

	contextJSON, err := json.Marshal(context)
	if err != nil {
		contextJSON = []byte("{}")
	}

	return &events.IngestedEvent{
		APIKeyID:   apiKeyID,
		Message:    message,
		TraceID:    conversationOf(span, context),
		IsError:    isError,
		DurationMS: spanDurationMS(span),
		Context:    string(contextJSON),
		Timestamp:  spanTime(span),
	}
}

func hasAgentAttributes(span *tracepb.Span) bool {
	for _, kv := range span.GetAttributes() {
		if strings.HasPrefix(kv.GetKey(), "gen_ai.") {
			return true
		}
	}
	return false
}

// isAgentContent names the attributes that hold what a person and a model
// said: prompts, answers, instructions, and tool arguments and results.
// LogNorth keeps names, counts, durations, and errors, never the content.
func isAgentContent(key string) bool {
	switch key {
	case "gen_ai.input.messages", "gen_ai.output.messages", "gen_ai.system_instructions",
		"gen_ai.tool.definitions", "gen_ai.tool.call.arguments", "gen_ai.tool.call.result":
		return true
	}
	// Older instrumentations: gen_ai.prompt.0.content, gen_ai.completion.0.content.
	return strings.HasPrefix(key, "gen_ai.prompt") || strings.HasPrefix(key, "gen_ai.completion")
}

// addSpanError names the error of a failed span: its status message, else the
// message of its exception event, else its error.type.
func addSpanError(context map[string]any, span *tracepb.Span) {
	for _, ev := range span.GetEvents() {
		if ev.GetName() != "exception" {
			continue
		}
		for _, kv := range ev.GetAttributes() {
			if _, exists := context[kv.GetKey()]; !exists {
				context[kv.GetKey()] = unwrapAnyValue(kv.GetValue())
			}
		}
		break
	}
	if msg := span.GetStatus().GetMessage(); msg != "" {
		context["error"] = msg
	}
	mapErrorAttribute(context, "exception.message", "error")
	mapErrorAttribute(context, "error.type", "error")
	if _, ok := context["error"]; !ok {
		context["error"] = "status ERROR"
	}
}

// conversationOf groups the spans of one conversation: gen_ai.conversation.id
// when the agent sends it, else the trace.
func conversationOf(span *tracepb.Span, context map[string]any) string {
	if id, ok := context["gen_ai.conversation.id"].(string); ok && id != "" {
		return id
	}
	traceID := hex.EncodeToString(span.GetTraceId())
	if isAllZeros(traceID) {
		return ""
	}
	return traceID
}

func spanDurationMS(span *tracepb.Span) int {
	start, end := span.GetStartTimeUnixNano(), span.GetEndTimeUnixNano()
	if start == 0 || end < start {
		return 0
	}
	return int((end - start) / uint64(time.Millisecond))
}

// spanTime is when the work ended, as a request event is written when the
// request ends.
func spanTime(span *tracepb.Span) time.Time {
	switch {
	case span.GetEndTimeUnixNano() > 0:
		return time.Unix(0, int64(span.GetEndTimeUnixNano()))
	case span.GetStartTimeUnixNano() > 0:
		return time.Unix(0, int64(span.GetStartTimeUnixNano()))
	default:
		return time.Now()
	}
}
