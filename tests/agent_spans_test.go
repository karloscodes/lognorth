package tests

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	collectortrace "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	commonpb "go.opentelemetry.io/proto/otlp/common/v1"
	resourcepb "go.opentelemetry.io/proto/otlp/resource/v1"
	tracepb "go.opentelemetry.io/proto/otlp/trace/v1"
	"google.golang.org/protobuf/proto"

	"lognorth/internal/apikeys"
	"lognorth/internal/events"
)

// An agent's spans (OpenTelemetry GenAI) arrive on /otel/v1/traces. While
// LOGNORTH_AGENTS is off they are dropped, as before.
func TestAgentSpans(t *testing.T) {
	t.Run("while LOGNORTH_AGENTS is off, every span is dropped as before", func(t *testing.T) {
		sa := setupSecurityApp(t)
		_, key, _ := apikeys.Create(sa.db, "invoice-bot")

		res := postSpans(sa, key, toolCall("lookup_order", 840))

		if res.StatusCode != http.StatusOK {
			t.Fatalf("status = %d, want 200", res.StatusCode)
		}
		if rows := ingestedRows(sa); len(rows) != 0 {
			t.Errorf("stored %d events, want none", len(rows))
		}
	})

	t.Run("a tool call is stored with its operation and duration, and other spans are not", func(t *testing.T) {
		t.Setenv("LOGNORTH_AGENTS", "true")
		sa := setupSecurityApp(t)
		_, key, _ := apikeys.Create(sa.db, "invoice-bot")
		web := &tracepb.Span{Name: "GET /orders", StartTimeUnixNano: 1, EndTimeUnixNano: 2,
			Attributes: []*commonpb.KeyValue{spanAttr("http.route", "/orders")}}

		res := postSpans(sa, key, toolCall("lookup_order", 840), web)

		if res.StatusCode != http.StatusOK {
			t.Fatalf("status = %d, want 200", res.StatusCode)
		}
		rows := ingestedRows(sa)
		if len(rows) != 1 {
			t.Fatalf("stored %d events, want only the tool call", len(rows))
		}
		ctx := contextOf(t, rows[0])
		if rows[0].Message != "execute_tool lookup_order" || rows[0].DurationMS != 840 || rows[0].IsError {
			t.Errorf("event = %q, %d ms, error %v; want execute_tool lookup_order, 840 ms, no error",
				rows[0].Message, rows[0].DurationMS, rows[0].IsError)
		}
		if ctx["operation"] != "execute_tool lookup_order" || ctx["service.name"] != "invoice-bot" {
			t.Errorf("context = %v, want the operation and the resource", ctx)
		}
	})

	t.Run("what the person and the model said stays out, and the counts stay in", func(t *testing.T) {
		t.Setenv("LOGNORTH_AGENTS", "true")
		sa := setupSecurityApp(t)
		_, key, _ := apikeys.Create(sa.db, "invoice-bot")
		chat := &tracepb.Span{Name: "chat claude-sonnet-5-5", StartTimeUnixNano: 1, EndTimeUnixNano: 2,
			Attributes: []*commonpb.KeyValue{
				spanAttr("gen_ai.operation.name", "chat"),
				spanAttr("gen_ai.input.messages", `[{"role":"user","content":"my card is 4242..."}]`),
				spanAttr("gen_ai.output.messages", `[{"role":"assistant","content":"Done."}]`),
				spanAttr("gen_ai.prompt.0.content", "my card is 4242..."),
				{Key: "gen_ai.usage.input_tokens", Value: &commonpb.AnyValue{Value: &commonpb.AnyValue_IntValue{IntValue: 1200}}},
			}}

		postSpans(sa, key, chat)

		ctx := contextOf(t, ingestedRows(sa)[0])
		for _, content := range []string{"gen_ai.input.messages", "gen_ai.output.messages", "gen_ai.prompt.0.content"} {
			if _, ok := ctx[content]; ok {
				t.Errorf("context keeps %s, want it dropped", content)
			}
		}
		if ctx["gen_ai.usage.input_tokens"] != float64(1200) {
			t.Errorf("input tokens = %v, want 1200", ctx["gen_ai.usage.input_tokens"])
		}
	})

	t.Run("a failed tool call is an error with its reason", func(t *testing.T) {
		t.Setenv("LOGNORTH_AGENTS", "true")
		sa := setupSecurityApp(t)
		_, key, _ := apikeys.Create(sa.db, "invoice-bot")
		failed := toolCall("lookup_order", 120)
		failed.Status = &tracepb.Status{Code: tracepb.Status_STATUS_CODE_ERROR, Message: "Order not found"}
		failed.Attributes = append(failed.Attributes, spanAttr("error.type", "NotFound"))

		postSpans(sa, key, failed)

		row := ingestedRows(sa)[0]
		ctx := contextOf(t, row)
		if !row.IsError || row.Message != "execute_tool lookup_order failed" {
			t.Errorf("event = %q, error %v; want execute_tool lookup_order failed, an error", row.Message, row.IsError)
		}
		if ctx["error"] != "Order not found" || ctx["error_class"] != "NotFound" {
			t.Errorf("error = %v, class = %v; want Order not found, NotFound", ctx["error"], ctx["error_class"])
		}
	})

	t.Run("the conversation id groups the spans of one conversation", func(t *testing.T) {
		t.Setenv("LOGNORTH_AGENTS", "true")
		sa := setupSecurityApp(t)
		_, key, _ := apikeys.Create(sa.db, "invoice-bot")
		inConversation := toolCall("lookup_order", 10)
		inConversation.Attributes = append(inConversation.Attributes, spanAttr("gen_ai.conversation.id", "conv_8f2a"))
		alone := toolCall("refund", 10)
		alone.TraceId = bytes.Repeat([]byte{0xab}, 16)

		postSpans(sa, key, inConversation, alone)

		rows := ingestedRows(sa)
		if rows[0].TraceID != "conv_8f2a" || rows[1].TraceID != "abababababababababababababababab" {
			t.Errorf("trace ids = %q, %q; want the conversation id, then the trace id", rows[0].TraceID, rows[1].TraceID)
		}
	})

	t.Run("each tool is an endpoint, with its calls and its failures", func(t *testing.T) {
		t.Setenv("LOGNORTH_AGENTS", "true")
		sa := setupSecurityApp(t)
		_, key, _ := apikeys.Create(sa.db, "invoice-bot")
		failed := toolCall("lookup_order", 120)
		failed.Status = &tracepb.Status{Code: tracepb.Status_STATUS_CODE_ERROR, Message: "Order not found"}
		postSpans(sa, key, toolCall("lookup_order", 840), failed, toolCall("refund", 300))

		processEvents(t, sa)

		var rows []struct {
			Path          string
			Total, Errors int64
		}
		sa.db.Model(&events.EndpointStat{}).Select("path, SUM(total) AS total, SUM(errors) AS errors").
			Group("path").Order("path").Scan(&rows)
		want := []struct {
			Path          string
			Total, Errors int64
		}{{"execute_tool lookup_order", 2, 1}, {"execute_tool refund", 1, 0}}
		if len(rows) != len(want) || rows[0] != want[0] || rows[1] != want[1] {
			t.Errorf("endpoints = %v, want %v", rows, want)
		}
	})
}

// toolCall is a span of the OpenTelemetry GenAI conventions for one tool call.
func toolCall(tool string, durationMS uint64) *tracepb.Span {
	start := uint64(1_700_000_000_000_000_000)
	return &tracepb.Span{
		Name:              "execute_tool " + tool,
		TraceId:           bytes.Repeat([]byte{0x01}, 16),
		StartTimeUnixNano: start,
		EndTimeUnixNano:   start + durationMS*1_000_000,
		Attributes: []*commonpb.KeyValue{
			spanAttr("gen_ai.operation.name", "execute_tool"),
			spanAttr("gen_ai.tool.name", tool),
		},
	}
}

func spanAttr(key, value string) *commonpb.KeyValue {
	return &commonpb.KeyValue{Key: key, Value: &commonpb.AnyValue{Value: &commonpb.AnyValue_StringValue{StringValue: value}}}
}

// postSpans sends spans as an OTLP exporter does: protobuf, gzip, the app key.
func postSpans(sa *securityApp, key string, spans ...*tracepb.Span) *http.Response {
	sa.t.Helper()
	request := &collectortrace.ExportTraceServiceRequest{ResourceSpans: []*tracepb.ResourceSpans{{
		Resource:   &resourcepb.Resource{Attributes: []*commonpb.KeyValue{spanAttr("service.name", "invoice-bot")}},
		ScopeSpans: []*tracepb.ScopeSpans{{Spans: spans}},
	}}}
	body, err := proto.Marshal(request)
	if err != nil {
		sa.t.Fatalf("marshal: %v", err)
	}
	var buf bytes.Buffer
	w := gzip.NewWriter(&buf)
	w.Write(body)
	w.Close()

	req := httptest.NewRequest("POST", "/otel/v1/traces", &buf)
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Content-Type", "application/x-protobuf")
	req.Header.Set("Content-Encoding", "gzip")
	res, err := sa.app.Server.Test(req)
	if err != nil {
		sa.t.Fatalf("request failed: %v", err)
	}
	return res
}

func ingestedRows(sa *securityApp) []events.IngestedEvent {
	var rows []events.IngestedEvent
	sa.db.Order("id").Find(&rows)
	return rows
}

func contextOf(t *testing.T, row events.IngestedEvent) map[string]any {
	t.Helper()
	var ctx map[string]any
	if err := json.Unmarshal([]byte(row.Context), &ctx); err != nil {
		t.Fatalf("context is not JSON: %v", err)
	}
	return ctx
}
