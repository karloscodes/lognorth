package jobs

import (
	"fmt"
	"testing"

	"lognorth/internal/apikeys"
	"lognorth/internal/events"
)

func TestEventProcessor_KeysStatsOnTheEndpoint(t *testing.T) {
	db := setupProcessorDB(t)
	key, _, _ := apikeys.Create(db, "shop")
	var batch []*events.IngestedEvent
	for id := 1; id <= 1000; id++ {
		status := 200
		if id%4 == 0 {
			status = 500
		}
		batch = append(batch, &events.IngestedEvent{
			APIKeyID: key.ID, Message: "GET /users", IsError: status >= 500,
			Context: fmt.Sprintf(`{"method":"GET","path":"/users/%d","status":%d}`, id, status),
		})
	}
	for _, slug := range []string{"hello-world", "second-post"} {
		batch = append(batch, &events.IngestedEvent{
			APIKeyID: key.ID, Message: "GET /posts",
			Context: fmt.Sprintf(`{"method":"GET","path":"/posts/%s","route":"/posts/:slug","status":200}`, slug),
		})
	}
	events.CreateIngested(db, batch)

	if err := NewEventProcessor().ProcessBatch(newJobCtx(db)); err != nil {
		t.Fatalf("ProcessBatch: %v", err)
	}

	var rows []struct {
		Path          string
		Total, Errors int64
	}
	db.Model(&events.EndpointStat{}).Select("path, SUM(total) AS total, SUM(errors) AS errors").Group("path").Order("path").Scan(&rows)
	want := "[{/posts/:slug 2 0} {/users/:id 1000 250}]"
	if got := fmt.Sprint(rows); got != want {
		t.Errorf("endpoints = %s, want %s", got, want)
	}
}

func TestEventProcessor_KeysStatsOnTheOperation(t *testing.T) {
	t.Setenv("LOGNORTH_AGENTS", "true")
	db := setupProcessorDB(t)
	key, _, _ := apikeys.Create(db, "invoice-bot")
	events.CreateIngested(db, []*events.IngestedEvent{
		{APIKeyID: key.ID, Message: "execute_tool lookup_order", Context: `{"operation":"execute_tool lookup_order"}`},
		{APIKeyID: key.ID, Message: "execute_tool lookup_order failed", IsError: true,
			Context: `{"operation":"execute_tool lookup_order","error":"Order not found"}`},
		{APIKeyID: key.ID, Message: "invoke_agent 3f2a9c1e-0b7d-4c55-9e1a-2d6f8b0c4a11",
			Context: `{"operation":"invoke_agent 3f2a9c1e-0b7d-4c55-9e1a-2d6f8b0c4a11"}`},
	})

	if err := NewEventProcessor().ProcessBatch(newJobCtx(db)); err != nil {
		t.Fatalf("ProcessBatch: %v", err)
	}

	var rows []struct {
		Path          string
		Total, Errors int64
	}
	db.Model(&events.EndpointStat{}).Select("path, SUM(total) AS total, SUM(errors) AS errors").Group("path").Order("path").Scan(&rows)
	want := "[{execute_tool lookup_order 2 1} {invoke_agent :id 1 0}]"
	if got := fmt.Sprint(rows); got != want {
		t.Errorf("endpoints = %s, want %s", got, want)
	}
}

func TestEventProcessor_KeepsThePathOfARequestWithAnOperation(t *testing.T) {
	t.Setenv("LOGNORTH_AGENTS", "true")
	db := setupProcessorDB(t)
	key, _, _ := apikeys.Create(db, "shop")
	events.CreateIngested(db, []*events.IngestedEvent{{APIKeyID: key.ID, Message: "POST /graphql",
		Context: `{"method":"POST","path":"/graphql","status":200,"operation":"CreateOrder"}`}})

	if err := NewEventProcessor().ProcessBatch(newJobCtx(db)); err != nil {
		t.Fatalf("ProcessBatch: %v", err)
	}

	var paths []string
	db.Model(&events.EndpointStat{}).Distinct("path").Pluck("path", &paths)
	if fmt.Sprint(paths) != "[/graphql]" {
		t.Errorf("endpoints = %v, want [/graphql]", paths)
	}
}

func TestEventProcessor_KeysNothingOnAnOperationWhileAgentsIsOff(t *testing.T) {
	db := setupProcessorDB(t)
	key, _, _ := apikeys.Create(db, "worker")
	events.CreateIngested(db, []*events.IngestedEvent{{APIKeyID: key.ID, Message: "sync done",
		Context: `{"operation":"nightly sync"}`}})

	if err := NewEventProcessor().ProcessBatch(newJobCtx(db)); err != nil {
		t.Fatalf("ProcessBatch: %v", err)
	}

	var count int64
	db.Model(&events.EndpointStat{}).Count(&count)
	if count != 0 {
		t.Errorf("endpoint stats = %d, want none: an install without LOGNORTH_AGENTS keys as before", count)
	}
}
