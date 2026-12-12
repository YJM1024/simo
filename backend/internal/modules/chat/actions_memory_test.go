package chat

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	corememory "simo/internal/core/memory"
	coresession "simo/internal/core/session"
)

func TestUnitM20MemorySearchScopesToolCallsAndPreservesOperatorScopes(t *testing.T) {
	port := &sol30MemoryPort{}
	owner := &sol30SessionPort{rows: []coresession.Session{{ID: "child", OwnerAgentID: "agent:reviewer"}}}
	m := &Module{memory: port, sessions: sol30SessionAdmin{owner}}
	args := map[string]any{"q": "delivery", "scope": "global, domain:session-other", "limit": 3, "maxChars": 80}
	if _, err := m.executeMemoryAction(t.Context(), " child ", "memory.search", args); err != nil {
		t.Fatal(err)
	}
	if port.search.SessionID != "child" || port.search.AgentID != "agent:reviewer" || port.search.Query != "delivery" ||
		port.search.Limit != 3 || port.search.MaxChars != 80 || !reflect.DeepEqual(port.search.Scopes, []string{"global", "domain:session-child", "domain:agent-reviewer"}) {
		t.Fatalf("model search escaped the established session scope: %+v", port.search)
	}
	if !reflect.DeepEqual(owner.calls, []string{"get:child"}) {
		t.Fatalf("search owner was not resolved from the selected session: %v", owner.calls)
	}

	operatorCtx := context.WithValue(t.Context(), localDecisionKey{}, true)
	if _, err := m.executeMemoryAction(operatorCtx, "child", "memory.search", args); err != nil {
		t.Fatal(err)
	}
	want := corememory.SearchRequest{Query: "delivery", Scopes: []string{"global", "domain:session-other"}, Limit: 3, MaxChars: 80}
	if !reflect.DeepEqual(port.search, want) {
		t.Fatalf("local operator search lost its requested scope/filter: got %+v want %+v", port.search, want)
	}

	if got := memoryActionScopes(" , "); got != nil {
		t.Fatalf("empty scope list = %#v", got)
	}
}

func TestUnitM20MemoryGetReadsByIDAndProjectsLegacyDetail(t *testing.T) {
	f := unitLoop(t)
	f.m.memory = &sol30MemoryPort{}
	operatorCtx := context.WithValue(t.Context(), localDecisionKey{}, true)
	f.sql.ExpectQuery("SELECT m.id,m.type,m.sub_type AS subType,m.owner_agent AS ownerAgent").
		WithArgs("item-501").WillReturnRows(sqlmock.NewRows([]string{
		"id", "type", "subType", "ownerAgent", "assertion", "attributedTo", "factKey", "content", "canonicalRefs", "source", "authority", "confidence", "status", "version", "layer", "importance", "strength", "validFrom", "validUntil", "kind", "scope", "conflictsWith", "rawRefs", "createdAt", "updatedAt",
	}).AddRow("item-501", "semantic", "", "agent:reviewer", "fact", "reviewer", "topic", "retained", `["can-1"]`, "user", "confirmed", 0.9, "active", int64(3), int64(1), int64(8), int64(2), int64(1), int64(0), "fact", "global", `[]`, `[]`, int64(1), int64(2)))
	f.sql.ExpectQuery("SELECT entity_id AS entityId FROM memory_entities WHERE memory_id=").
		WithArgs("item-501").WillReturnRows(sqlmock.NewRows([]string{"entityId"}).AddRow("entity-1"))
	f.sql.ExpectQuery("SELECT version,content,status,created_at AS createdAt FROM memory_item_history").
		WithArgs("item-501").WillReturnRows(sqlmock.NewRows([]string{"version", "content", "status", "createdAt"}).AddRow(int64(1), "before", "active", int64(1)))
	f.sql.ExpectQuery("SELECT attributed_to AS attributedTo,stance,confidence,source FROM attribution").
		WithArgs("item-501").WillReturnRows(sqlmock.NewRows([]string{"attributedTo", "stance", "confidence", "source"}).AddRow("reviewer", "supports", 0.9, "user"))
	f.sql.ExpectQuery("SELECT id,type,memory_a AS memoryA,memory_b AS memoryB,status,reason,created_at AS createdAt FROM conflicts").
		WithArgs("item-501", "item-501").WillReturnRows(sqlmock.NewRows([]string{"id", "type", "memoryA", "memoryB", "status", "reason", "createdAt"}).AddRow("conflict-1", "semantic", "item-501", "item-2", "open", "dispute", int64(3)))

	value, err := f.m.executeMemoryGetAction(operatorCtx, "main", map[string]any{"id": " item-501 "})
	if err != nil {
		t.Fatal(err)
	}
	result := value.(map[string]any)
	item := result["item"].(map[string]any)
	if result["id"] != "item-501" || result["scope"] != "global" || item["id"] != "item-501" ||
		!reflect.DeepEqual(result["canonicalRefs"], []string{"can-1"}) || len(result["history"].([]map[string]any)) != 1 ||
		len(result["attribution"].([]map[string]any)) != 1 || len(result["conflicts"].([]map[string]any)) != 1 {
		t.Fatalf("legacy detail projection = %#v", result)
	}
	if _, err := f.m.executeMemoryGetAction(operatorCtx, "main", map[string]any{"id": "  "}); err == nil {
		t.Fatal("empty ID was accepted")
	}
}

func TestUnitM20MemoryGetRestrictsToolRelationsAndHidesMissingRows(t *testing.T) {
	f := unitLoop(t)
	f.m.memory = &sol30MemoryPort{}
	f.m.sessions = sol30SessionAdmin{&sol30SessionPort{rows: []coresession.Session{{ID: "main", OwnerAgentID: "reviewer"}}}}
	detailQuery := "SELECT m.id,m.type,m.sub_type AS subType,m.owner_agent AS ownerAgent"
	visibilityArgs := []driver.Value{"domain:session-main", "domain:agent-reviewer", "reviewer", "agent:reviewer", "domain:session-main"}
	f.sql.ExpectQuery(detailQuery).WithArgs(append([]driver.Value{"target"}, visibilityArgs...)...).
		WillReturnRows(sqlmock.NewRows([]string{"id", "type", "subType", "ownerAgent", "assertion", "attributedTo", "factKey", "content", "canonicalRefs", "source", "authority", "confidence", "status", "version", "layer", "importance", "strength", "validFrom", "validUntil", "kind", "scope", "conflictsWith", "rawRefs", "createdAt", "updatedAt"}).
			AddRow("target", "semantic", "", "agent:reviewer", "fact", "reviewer", "k", "visible", `["can-visible","can-hidden"]`, "user", "confirmed", 0.9, "active", int64(1), int64(1), int64(5), int64(1), int64(1), int64(0), "fact", "global", `["mem-visible","mem-hidden"]`, `[]`, int64(1), int64(2)))
	f.sql.ExpectQuery("SELECT c.id FROM canonical_units c WHERE c.id IN").WithArgs("can-visible", "can-hidden", "main").
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow("can-visible"))
	f.sql.ExpectQuery("SELECT m.id FROM memories m WHERE m.id IN").WithArgs(append([]driver.Value{"mem-visible", "mem-hidden"}, visibilityArgs...)...).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow("mem-visible"))
	f.sql.ExpectQuery("SELECT entity_id AS entityId FROM memory_entities WHERE memory_id=").WithArgs("target").
		WillReturnRows(sqlmock.NewRows([]string{"entityId"}))
	f.sql.ExpectQuery("SELECT version,content,status,created_at AS createdAt FROM memory_item_history").WithArgs("target").
		WillReturnRows(sqlmock.NewRows([]string{"version", "content", "status", "createdAt"}))
	f.sql.ExpectQuery("SELECT attributed_to AS attributedTo,stance,confidence,source FROM attribution").WithArgs("target").
		WillReturnRows(sqlmock.NewRows([]string{"attributedTo", "stance", "confidence", "source"}))
	f.sql.ExpectQuery("SELECT id,type,memory_a AS memoryA,memory_b AS memoryB,status,reason,created_at AS createdAt FROM conflicts").
		WithArgs(append([]driver.Value{"target", "target", "target"}, visibilityArgs...)...).
		WillReturnRows(sqlmock.NewRows([]string{"id", "type", "memoryA", "memoryB", "status", "reason", "createdAt"}))
	value, err := f.m.executeMemoryGetAction(t.Context(), "main", map[string]any{"id": "target"})
	if err != nil {
		t.Fatal(err)
	}
	result := value.(map[string]any)
	item := result["item"].(map[string]any)
	if !reflect.DeepEqual(result["canonicalRefs"], []string{"can-visible"}) ||
		!reflect.DeepEqual(item["conflictsWith"], []string{"mem-visible"}) {
		t.Fatalf("tool detail included hidden relationship IDs: %#v", result)
	}

	f.sql.ExpectQuery(detailQuery).WithArgs(append([]driver.Value{"hidden"}, visibilityArgs...)...).
		WillReturnRows(sqlmock.NewRows([]string{"id", "type", "subType", "ownerAgent", "assertion", "attributedTo", "factKey", "content", "canonicalRefs", "source", "authority", "confidence", "status", "version", "layer", "importance", "strength", "validFrom", "validUntil", "kind", "scope", "conflictsWith", "rawRefs", "createdAt", "updatedAt"}))
	_, err = f.m.executeMemoryGetAction(t.Context(), "main", map[string]any{"id": "hidden"})
	var actionErr *actionError
	if !errors.As(err, &actionErr) || actionErr.Status != http.StatusNotFound || actionErr.Message != "记忆不存在" {
		t.Fatalf("invisible row should be indistinguishable from missing: %v", err)
	}
}

func TestUnitM20LegacyMemoryActionsPreserveOperatorProjections(t *testing.T) {
	f := unitLoop(t)
	port := &sol30MemoryPort{items: []corememory.Item{{ID: "legacy-item", Scope: "global"}}}
	f.m.memory = port
	ctx := context.WithValue(t.Context(), localDecisionKey{}, true)
	for _, name := range []string{"memory.entities", "memory.agents", "memory.graph", "memory.pyramid", "memory.traverse", "memory.conflicts"} {
		args := map[string]any{"kind": "project", "q": "needle", "limit": 7, "entityId": "entity-1", "depth": 2, "level": 3, "view": "evidence"}
		value, err := f.m.executeLegacyMemoryReadAction(ctx, "operator-session", name, args)
		if err != nil || value == nil {
			t.Fatalf("operator legacy %s projection = %#v (%v)", name, value, err)
		}
	}
}

func TestUnitM20MemoryTimelineActionProjectsFactsAndEmptyResults(t *testing.T) {
	f := unitLoop(t)
	operatorCtx := context.WithValue(t.Context(), localDecisionKey{}, true)
	f.m.memory = &sol30MemoryPort{}
	f.sql.ExpectQuery("SELECT fact_key,predicate,qualifier_json,active_memory_id,active_since,").
		WithArgs("entity-1").WillReturnRows(sqlmock.NewRows([]string{
		"fact_key", "predicate", "qualifier_json", "active_memory_id", "active_since", "disputed_memory_ids_json",
	}).AddRow("city", "lives_in", `{"city":"Oslo"}`, "mem-1", int64(42), `["mem-2"]`))
	data, err := f.m.executeMemoryAction(operatorCtx, "main", "memory.timeline", map[string]any{"id": " entity-1 "})
	if err != nil {
		t.Fatal(err)
	}
	result := data.(map[string]any)
	facts := result["facts"].([]map[string]any)
	if result["ok"] != true || len(facts) != 1 || facts[0]["activeMemoryId"] != "mem-1" ||
		!reflect.DeepEqual(facts[0]["disputedMemoryIds"], []string{"mem-2"}) || len(result["events"].([]any)) != 0 {
		t.Fatalf("timeline projection = %#v", result)
	}

	f.sql.ExpectQuery("SELECT fact_key,predicate,qualifier_json,active_memory_id,active_since,").
		WithArgs("empty").WillReturnRows(sqlmock.NewRows([]string{
		"fact_key", "predicate", "qualifier_json", "active_memory_id", "active_since", "disputed_memory_ids_json",
	}))
	empty, err := f.m.executeMemoryAction(operatorCtx, "main", "memory.timeline", map[string]any{"id": "empty"})
	if err != nil || len(empty.(map[string]any)["facts"].([]map[string]any)) != 0 {
		t.Fatalf("empty timeline = %#v, %v", empty, err)
	}
	f.sql.ExpectQuery("SELECT fact_key,predicate,qualifier_json,active_memory_id,active_since,").
		WithArgs("unavailable").WillReturnError(errors.New("private SQL diagnostic"))
	_, err = f.m.executeMemoryAction(operatorCtx, "main", "memory.timeline", map[string]any{"id": "unavailable"})
	var actionErr *actionError
	if !errors.As(err, &actionErr) || actionErr.Status != http.StatusInternalServerError || actionErr.Message == "private SQL diagnostic" {
		t.Fatalf("timeline storage failure was not sanitized: %v", err)
	}
	f.sql.ExpectQuery("SELECT fact_key,predicate,qualifier_json,active_memory_id,active_since,").
		WithArgs("broken-row").WillReturnRows(sqlmock.NewRows([]string{
		"fact_key", "predicate", "qualifier_json", "active_memory_id", "active_since", "disputed_memory_ids_json",
	}).AddRow("bad", "lives_in", "{}", "m1", int64(1), "[]").RowError(0, errors.New("row read failed")))
	_, err = f.m.executeMemoryAction(operatorCtx, "main", "memory.timeline", map[string]any{"id": "broken-row"})
	if !errors.As(err, &actionErr) || actionErr.Status != http.StatusInternalServerError {
		t.Fatalf("timeline row failure was not rejected: %v", err)
	}
}

func TestUnitM20CanonicalActionReturnsAttributionAndHidesStorageErrors(t *testing.T) {
	f := unitLoop(t)
	operatorCtx := context.WithValue(t.Context(), localDecisionKey{}, true)
	f.m.memory = &sol30MemoryPort{}
	f.sql.ExpectQuery("SELECT id,canonical_key,canonical_text,raw_refs_json,frame_json,status,canonicalizer_version,created_at").
		WithArgs("canon-1").WillReturnRows(sqlmock.NewRows([]string{
		"id", "canonical_key", "canonical_text", "raw_refs_json", "frame_json", "status", "canonicalizer_version", "created_at",
	}).AddRow("canon-1", "claim", "The claim", `["raw-1"]`, `{"kind":"fact"}`, "active", "v3", int64(5)))
	f.sql.ExpectQuery("SELECT id,entity_id AS entityId,mention_text AS mentionText,role,resolved,confidence").
		WithArgs("canon-1").WillReturnRows(sqlmock.NewRows([]string{"id", "entityId", "mentionText", "role", "resolved", "confidence"}).
		AddRow("mention-1", "person-1", "The claim", "subject", int64(1), 0.9))
	data, err := f.m.executeMemoryAction(operatorCtx, "main", "memory.canonical", map[string]any{"id": "canon-1"})
	if err != nil {
		t.Fatal(err)
	}
	result := data.(map[string]any)
	canonical := result["canonical"].(map[string]any)
	mentions := result["mentions"].([]map[string]any)
	if canonical["id"] != "canon-1" || canonical["text"] != "The claim" ||
		!reflect.DeepEqual(result["rawRefs"], []string{"raw-1"}) || len(mentions) != 1 || mentions[0]["resolved"] != true {
		t.Fatalf("canonical projection = %#v", result)
	}

	f.sql.ExpectQuery("SELECT id,canonical_key,canonical_text,raw_refs_json,frame_json,status,canonicalizer_version,created_at").
		WithArgs("private-other").WillReturnError(errors.New("storage detail must not escape"))
	_, err = f.m.executeMemoryAction(operatorCtx, "main", "memory.canonical", map[string]any{"id": "private-other"})
	var actionErr *actionError
	if !errors.As(err, &actionErr) || actionErr.Status != http.StatusInternalServerError || actionErr.Message == "storage detail must not escape" {
		t.Fatalf("storage failure was not hidden behind generic action error: %v", err)
	}
	f.sql.ExpectQuery("SELECT id,canonical_key,canonical_text,raw_refs_json,frame_json,status,canonicalizer_version,created_at").
		WithArgs("corrupt").WillReturnRows(sqlmock.NewRows([]string{
		"id", "canonical_key", "canonical_text", "raw_refs_json", "frame_json", "status", "canonicalizer_version", "created_at",
	}).AddRow("corrupt", "key", "text", "[]", "{}", "ok", "v3", int64(1)))
	f.sql.ExpectQuery("SELECT id,entity_id AS entityId,mention_text AS mentionText,role,resolved,confidence").
		WithArgs("corrupt").WillReturnRows(sqlmock.NewRows([]string{"id", "entityId", "mentionText", "role", "resolved", "confidence"}).
		AddRow("mention", "entity", "text", "subject", int64(1), 0.8).RowError(0, errors.New("mention rows failed")))
	_, err = f.m.executeMemoryAction(operatorCtx, "main", "memory.canonical", map[string]any{"id": "corrupt"})
	if !errors.As(err, &actionErr) || actionErr.Status != http.StatusInternalServerError || actionErr.Message == "mention rows failed" {
		t.Fatalf("mention read failure was not sanitized: %v", err)
	}
	f.sql.ExpectQuery("SELECT id,canonical_key,canonical_text,raw_refs_json,frame_json,status,canonicalizer_version,created_at").
		WithArgs("mentions-offline").WillReturnRows(sqlmock.NewRows([]string{
		"id", "canonical_key", "canonical_text", "raw_refs_json", "frame_json", "status", "canonicalizer_version", "created_at",
	}).AddRow("mentions-offline", "key", "text", "null", "{}", "ok", "v3", int64(1)))
	f.sql.ExpectQuery("SELECT id,entity_id AS entityId,mention_text AS mentionText,role,resolved,confidence").
		WithArgs("mentions-offline").WillReturnError(errors.New("mentions unavailable"))
	_, err = f.m.executeMemoryAction(operatorCtx, "main", "memory.canonical", map[string]any{"id": "mentions-offline"})
	if !errors.As(err, &actionErr) || actionErr.Status != http.StatusInternalServerError {
		t.Fatalf("mentions query failure was not rejected: %v", err)
	}
}

func TestUnitM20MemoryActionsValidateIdentifiersAndCanonicalMissing(t *testing.T) {
	f := unitLoop(t)
	operatorCtx := context.WithValue(t.Context(), localDecisionKey{}, true)
	f.m.memory = &sol30MemoryPort{}
	for _, name := range []string{"memory.timeline", "memory.canonical"} {
		_, err := f.m.executeMemoryAction(t.Context(), "main", name, map[string]any{})
		var actionErr *actionError
		if !errors.As(err, &actionErr) || actionErr.Status != http.StatusBadRequest || actionErr.Code != "INVALID_ACTION_ARGS" {
			t.Fatalf("%s missing identifier: %v", name, err)
		}
	}
	f.sql.ExpectQuery("SELECT id,canonical_key,canonical_text,raw_refs_json,frame_json,status,canonicalizer_version,created_at").
		WithArgs("missing").WillReturnError(sql.ErrNoRows)
	_, err := f.m.executeMemoryAction(operatorCtx, "main", "memory.canonical", map[string]any{"id": "missing"})
	var actionErr *actionError
	if !errors.As(err, &actionErr) || actionErr.Status != http.StatusNotFound || actionErr.Code != "not_found" {
		t.Fatalf("missing canonical error = %v", err)
	}

	for _, name := range []string{"memory.timeline", "memory.canonical"} {
		m := &Module{store: f.m.store}
		_, err := m.executeMemoryAction(t.Context(), "main", name, map[string]any{"id": "record"})
		if !errors.As(err, &actionErr) || actionErr.Status != http.StatusNotFound || actionErr.Code != "NOT_FOUND" {
			t.Fatalf("%s with disabled memory module = %v", name, err)
		}
	}
}

func TestUnitM20AgentMemoryActionProjectsVisibleRowsAndBoundsLimit(t *testing.T) {
	operatorCtx := context.WithValue(t.Context(), localDecisionKey{}, true)
	f := unitLoop(t)
	f.m.memory = &sol30MemoryPort{}
	columns := []string{"id", "type", "subType", "ownerAgent", "assertion", "factKey", "content", "status", "layer", "importance", "validFrom", "validUntil", "source", "authority", "createdAt", "updatedAt"}
	f.sql.ExpectQuery("SELECT id,type,sub_type AS subType,owner_agent AS ownerAgent").
		WithArgs("agent:reviewer", "reviewer", 20).
		WillReturnRows(sqlmock.NewRows(columns).AddRow("m-1", "fact", "", "reviewer", "claim", "k", "text", "active", 1, 8, int64(10), int64(0), "user", "confirmed", int64(11), int64(12)))
	value, err := f.m.executeMemoryAction(operatorCtx, "main", "memory.agent-memory", map[string]any{"id": " agent:reviewer ", "limit": 999})
	if err != nil {
		t.Fatal(err)
	}
	items := value.(map[string]any)["items"].([]map[string]any)
	if f.sql.ExpectationsWereMet() != nil || len(items) != 1 || items[0]["id"] != "m-1" || items[0]["content"] != "text" || items[0]["ownerAgent"] != "reviewer" {
		t.Fatalf("agent memory projection = %#v", value)
	}

	fail := unitLoop(t)
	fail.m.memory = &sol30MemoryPort{}
	fail.sql.ExpectQuery("SELECT id,type,sub_type AS subType,owner_agent AS ownerAgent").
		WithArgs("agent:reviewer", "reviewer", 20).WillReturnError(errors.New("private rows diagnostic"))
	_, err = fail.m.executeMemoryAction(operatorCtx, "main", "memory.agent-memory", map[string]any{"id": "reviewer", "limit": 0})
	var actionErr *actionError
	if !errors.As(err, &actionErr) || actionErr.Status != http.StatusInternalServerError || actionErr.Message == "private rows diagnostic" {
		t.Fatalf("agent memory storage error was not sanitized: %v", err)
	}

	_, err = fail.m.executeMemoryAction(operatorCtx, "main", "memory.agent-memory", map[string]any{})
	if !errors.As(err, &actionErr) || actionErr.Status != http.StatusBadRequest {
		t.Fatalf("agent memory accepted an empty agent id: %v", err)
	}
}

func TestUnitM20MemoryListAppliesQueryScopeStatusAndLimit(t *testing.T) {
	operatorCtx := context.WithValue(t.Context(), localDecisionKey{}, true)
	port := &sol30MemoryPort{items: []corememory.Item{
		{ID: "domain-1", Scope: "domain:project-a", Content: "release notes", Status: "active"},
		{ID: "task-1", Scope: "task:task-a", Content: "release summary", Status: "active"},
		{ID: "domain-2", Scope: "domain:project-a", Content: "release draft", Status: "archived"},
		{ID: "global", Scope: "global", Content: "release notes", Status: "active"},
		{ID: "other", Scope: "domain:project-b", Content: "unrelated", Status: "active"},
	}}
	m := &Module{memory: port}
	value, err := m.executeMemoryAction(operatorCtx, "main", "memory.list", map[string]any{
		"q": " RELEASE ", "scope": " domain:, task: ", "status": "active", "limit": 2,
	})
	if err != nil {
		t.Fatal(err)
	}
	data := value.(map[string]any)
	items := data["items"].([]corememory.Item)
	if port.filter != (corememory.ItemFilter{Scopes: "domain:,task:", Query: "RELEASE", Status: "active", Limit: 2}) || len(items) != 2 ||
		items[0].ID != "domain-1" || items[1].ID != "task-1" || data["total"] != 2 {
		t.Fatalf("filtered list = %#v (source filter %+v)", data, port.filter)
	}
	query := data["query"].(map[string]any)
	if query["q"] != "RELEASE" || query["status"] != "active" || query["limit"] != 2 || !memoryScopeMatches("task:task-a", []string{"domain:", "task:"}) {
		t.Fatalf("list query projection or scope prefixes = %#v", query)
	}

	port.err = errors.New("storage unavailable")
	_, err = m.executeMemoryAction(operatorCtx, "main", "memory.list", nil)
	var actionErr *actionError
	if !errors.As(err, &actionErr) || actionErr.Status != http.StatusInternalServerError {
		t.Fatalf("list service failure = %v", err)
	}
	_, err = (&Module{}).executeMemoryAction(operatorCtx, "main", "memory.list", nil)
	if !errors.As(err, &actionErr) || actionErr.Status != http.StatusNotFound {
		t.Fatalf("disabled list action = %v", err)
	}
}

func TestUnitM20ToolMemoryReadsUseCurrentSessionVisibility(t *testing.T) {
	f := unitLoop(t)
	f.m.memory = &sol30MemoryPort{items: []corememory.Item{
		{ID: "visible", Type: "fact", OwnerAgent: "agent:reviewer", Scope: "domain:session-child", Content: "private visible", Status: "active", UpdatedAt: 5},
		{ID: "retracted", Type: "fact", OwnerAgent: "reviewer", Scope: "domain:session-child", Content: "old", Status: "retracted"},
		{ID: "other-owner", Type: "fact", OwnerAgent: "builder", Scope: "global", Content: "other", Status: "active"},
	}}
	owner := &sol30SessionPort{rows: []coresession.Session{{ID: "child", OwnerAgentID: "agent:reviewer"}}}
	f.m.sessions = sol30SessionAdmin{owner}
	f.sql.ExpectQuery("SELECT m.id FROM memories m WHERE m.id IN").
		WithArgs("visible", "retracted", "other-owner", "domain:session-child", "domain:agent-reviewer", "reviewer", "agent:reviewer", "domain:session-child").
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow("visible").AddRow("retracted").AddRow("other-owner"))
	value, err := f.m.executeMemoryAction(t.Context(), " child ", "memory.agent-memory", map[string]any{"id": " agent:reviewer ", "limit": 1})
	if err != nil {
		t.Fatal(err)
	}
	items := value.(map[string]any)["items"].([]map[string]any)
	if len(items) != 1 || items[0]["id"] != "visible" || items[0]["ownerAgent"] != "agent:reviewer" || f.m.memory.(*sol30MemoryPort).filter != (corememory.ItemFilter{SessionID: "child", AgentID: "agent:reviewer", OwnerAgent: "agent:reviewer", Status: "all", Limit: 1}) {
		t.Fatalf("session-visible agent memory = %#v", value)
	}
	if !reflect.DeepEqual(owner.calls, []string{"get:child"}) {
		t.Fatalf("tool owner was not derived from the selected session: %v", owner.calls)
	}
	f.sql.ExpectQuery("SELECT m.id FROM memories m WHERE m.id IN").
		WithArgs("visible", "retracted", "other-owner", "domain:session-child", "domain:agent-reviewer", "reviewer", "agent:reviewer", "domain:session-child").
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow("visible").AddRow("retracted").AddRow("other-owner"))
	value, err = f.m.executeMemoryAction(t.Context(), "child", "memory.agent-memory", map[string]any{"id": "builder"})
	if err != nil || len(value.(map[string]any)["items"].([]map[string]any)) != 1 ||
		value.(map[string]any)["items"].([]map[string]any)[0]["id"] != "other-owner" {
		t.Fatalf("target agent selection widened or over-restricted the current readset: value=%#v err=%v", value, err)
	}
}

func TestUnitM20ToolMemoryListFiltersOnlyRowsVisibleToSession(t *testing.T) {
	f := unitLoop(t)
	f.m.memory = &sol30MemoryPort{items: []corememory.Item{
		{ID: "own", Scope: "domain:project-a", Content: "violet release", Status: "active"},
		{ID: "sibling", Scope: "domain:project-b", Content: "violet sibling", Status: "active"},
		{ID: "global", Scope: "global", Content: "violet release", Status: "active"},
	}}
	f.m.sessions = sol30SessionAdmin{&sol30SessionPort{rows: []coresession.Session{{ID: "child", OwnerAgentID: "reviewer"}}}}
	f.sql.ExpectQuery("SELECT m.id FROM memories m WHERE m.id IN").
		WithArgs("own", "sibling", "global", "domain:session-child", "domain:agent-reviewer", "reviewer", "agent:reviewer", "domain:session-child").
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow("own").AddRow("global"))
	value, err := f.m.executeMemoryAction(t.Context(), "child", "memory.list", map[string]any{
		"q": "VIOLET", "scope": "domain:,global", "status": "active", "limit": 40,
	})
	if err != nil {
		t.Fatal(err)
	}
	data := value.(map[string]any)
	items := data["items"].([]corememory.Item)
	if len(items) != 2 || items[0].ID != "own" || items[1].ID != "global" || data["total"] != 2 {
		t.Fatalf("tool-scoped memory list = %#v", data)
	}
}

func TestUnitM20ToolTimelineAndCanonicalQueryAreSessionRestricted(t *testing.T) {
	f := unitLoop(t)
	f.m.memory = &sol30MemoryPort{}
	f.m.sessions = sol30SessionAdmin{&sol30SessionPort{rows: []coresession.Session{{ID: "child", OwnerAgentID: "reviewer"}}}}
	f.sql.ExpectQuery("SELECT fact_key,predicate,qualifier_json,active_memory_id,active_since,").
		WithArgs("entity", "domain:session-child", "domain:agent-reviewer", "reviewer", "agent:reviewer", "domain:session-child").
		WillReturnRows(sqlmock.NewRows([]string{"fact_key", "predicate", "qualifier_json", "active_memory_id", "active_since", "disputed_memory_ids_json"}).
			AddRow("fact-child", "owned_by", "{}", "mem-child", int64(2), "[]"))
	value, err := f.m.executeMemoryAction(t.Context(), "child", "memory.timeline", map[string]any{"id": "entity"})
	if err != nil || value.(map[string]any)["facts"].([]map[string]any)[0]["factKey"] != "fact-child" {
		t.Fatalf("tool timeline = %#v, %v", value, err)
	}
	f.sql.ExpectQuery("SELECT id,canonical_key,canonical_text,raw_refs_json,frame_json,status,canonicalizer_version,created_at").
		WithArgs("canon-child", "child").WillReturnRows(sqlmock.NewRows([]string{"id", "canonical_key", "canonical_text", "raw_refs_json", "frame_json", "status", "canonicalizer_version", "created_at"}).
		AddRow("canon-child", "claim", "session claim", `["raw-child"]`, `{}`, "ok", "v3", int64(3)))
	f.sql.ExpectQuery("SELECT id,entity_id AS entityId,mention_text AS mentionText,role,resolved,confidence").
		WithArgs("canon-child", "child").WillReturnRows(sqlmock.NewRows([]string{"id", "entityId", "mentionText", "role", "resolved", "confidence"}).
		AddRow("mention-child", "entity", "session claim", "subject", int64(1), 0.8))
	value, err = f.m.executeMemoryAction(t.Context(), "child", "memory.canonical", map[string]any{"id": "canon-child"})
	if err != nil {
		t.Fatal(err)
	}
	canonical := value.(map[string]any)["canonical"].(map[string]any)
	if canonical["text"] != "session claim" || len(value.(map[string]any)["mentions"].([]map[string]any)) != 1 {
		t.Fatalf("tool canonical provenance = %#v", value)
	}
}

func TestUnitM20MemoryActionsFailClosedOnDisabledServicesAndReadErrors(t *testing.T) {
	operatorCtx := context.WithValue(t.Context(), localDecisionKey{}, true)
	var actionErr *actionError
	if got, err := (&Module{}).executeMemoryAction(operatorCtx, "main", "memory.search", nil); err != nil || got.(corememory.SearchResult).Query != "" {
		t.Fatalf("disabled search did not retain the empty public result: value=%#v err=%v", got, err)
	}
	for _, name := range []string{"memory.timeline", "memory.agent-memory", "memory.entity.get", "memory.list", "memory.canonical"} {
		args := map[string]any{"id": "record"}
		_, err := (&Module{}).executeMemoryAction(operatorCtx, "main", name, args)
		if !errors.As(err, &actionErr) || actionErr.Status != http.StatusNotFound {
			t.Errorf("disabled %s status = %v", name, err)
		}
	}
	_, err := (&Module{memory: &sol30MemoryPort{}}).executeMemoryAction(operatorCtx, "main", "memory.agent-memory", map[string]any{"id": "reviewer"})
	if !errors.As(err, &actionErr) || actionErr.Status != http.StatusNotFound {
		t.Fatalf("operator agent memory without SQL store was accepted: %v", err)
	}
	_, err = (&Module{memory: &sol30MemoryPort{}}).executeMemoryAction(operatorCtx, "main", "memory.entity.get", nil)
	if !errors.As(err, &actionErr) || actionErr.Status != http.StatusBadRequest {
		t.Fatalf("entity read without id was accepted: %v", err)
	}

	entityFailure := unitLoop(t)
	entityFailure.m.memory = &sol30MemoryPort{}
	entityFailure.sql.ExpectQuery("SELECT id,kind,name,canonical_name AS canonicalName").WithArgs("broken").
		WillReturnError(errors.New("private entity read error"))
	_, err = entityFailure.m.executeMemoryAction(operatorCtx, "main", "memory.entity.get", map[string]any{"id": "broken"})
	if !errors.As(err, &actionErr) || actionErr.Status != http.StatusInternalServerError || actionErr.Message == "private entity read error" {
		t.Fatalf("entity store error was not sanitized: %v", err)
	}

	toolItemsFailure := unitLoop(t)
	toolItemsFailure.m.memory = &sol30MemoryPort{err: errors.New("memory item service failed")}
	toolItemsFailure.m.sessions = sol30SessionAdmin{&sol30SessionPort{rows: []coresession.Session{{ID: "child", OwnerAgentID: "reviewer"}}}}
	_, err = toolItemsFailure.m.executeMemoryAction(t.Context(), "child", "memory.agent-memory", map[string]any{"id": "reviewer"})
	if !errors.As(err, &actionErr) || actionErr.Status != http.StatusInternalServerError {
		t.Fatalf("agent memory service failure was not sanitized: %v", err)
	}

	toolVisibilityFailure := unitLoop(t)
	toolVisibilityFailure.m.memory = &sol30MemoryPort{items: []corememory.Item{{ID: "m-1", OwnerAgent: "reviewer"}}}
	toolVisibilityFailure.m.sessions = sol30SessionAdmin{&sol30SessionPort{rows: []coresession.Session{{ID: "child", OwnerAgentID: "reviewer"}}}}
	toolVisibilityFailure.sql.ExpectQuery("SELECT m.id FROM memories m WHERE m.id IN").
		WithArgs("m-1", "domain:session-child", "domain:agent-reviewer", "reviewer", "agent:reviewer", "domain:session-child").
		WillReturnError(errors.New("memory ACL query failed"))
	_, err = toolVisibilityFailure.m.executeMemoryAction(t.Context(), "child", "memory.agent-memory", map[string]any{"id": "reviewer"})
	if !errors.As(err, &actionErr) || actionErr.Status != http.StatusInternalServerError {
		t.Fatalf("agent memory visibility query failure was not sanitized: %v", err)
	}

	listVisibilityFailure := unitLoop(t)
	listVisibilityFailure.m.memory = &sol30MemoryPort{items: []corememory.Item{{ID: "m-1"}}}
	listVisibilityFailure.m.sessions = sol30SessionAdmin{&sol30SessionPort{rows: []coresession.Session{{ID: "child", OwnerAgentID: "reviewer"}}}}
	listVisibilityFailure.sql.ExpectQuery("SELECT m.id FROM memories m WHERE m.id IN").
		WithArgs("m-1", "domain:session-child", "domain:agent-reviewer", "reviewer", "agent:reviewer", "domain:session-child").
		WillReturnError(errors.New("memory list ACL query failed"))
	_, err = listVisibilityFailure.m.executeMemoryAction(t.Context(), "child", "memory.list", nil)
	if !errors.As(err, &actionErr) || actionErr.Status != http.StatusInternalServerError {
		t.Fatalf("memory list visibility query failure was not sanitized: %v", err)
	}

	timelineScanFailure := unitLoop(t)
	timelineScanFailure.m.memory = &sol30MemoryPort{}
	timelineScanFailure.sql.ExpectQuery("SELECT fact_key,predicate,qualifier_json,active_memory_id,active_since,").
		WithArgs("bad-number").WillReturnRows(sqlmock.NewRows([]string{"fact_key", "predicate", "qualifier_json", "active_memory_id", "active_since", "disputed_memory_ids_json"}).
		AddRow("fact", "owns", "{}", "mem", "not-an-integer", "[]"))
	_, err = timelineScanFailure.m.executeMemoryAction(operatorCtx, "main", "memory.timeline", map[string]any{"id": "bad-number"})
	if !errors.As(err, &actionErr) || actionErr.Status != http.StatusInternalServerError {
		t.Fatalf("invalid timeline row was not rejected: %v", err)
	}

	listServiceFailure := unitLoop(t)
	listServiceFailure.m.memory = &sol30MemoryPort{err: errors.New("memory service failed")}
	_, err = listServiceFailure.m.executeMemoryAction(operatorCtx, "main", "memory.list", nil)
	if !errors.As(err, &actionErr) || actionErr.Status != http.StatusInternalServerError {
		t.Fatalf("memory list service failure was not rejected: %v", err)
	}
}

func TestUnitM20EntityGetProjectsRelationshipsCountsAndRecentMemories(t *testing.T) {
	operatorCtx := context.WithValue(t.Context(), localDecisionKey{}, true)
	f := unitLoop(t)
	f.m.memory = &sol30MemoryPort{}
	f.sql.ExpectQuery("SELECT id,kind,name,canonical_name AS canonicalName").WithArgs("entity-a").
		WillReturnRows(sqlmock.NewRows([]string{"id", "kind", "name", "canonicalName", "ownerAgent", "status", "createdAt", "updatedAt"}).
			AddRow("entity-a", "project", "A", "a", "reviewer", "active", int64(1), int64(2)))
	f.sql.ExpectQuery("SELECT er.from_entity AS \\\"from\\\",er.to_entity AS \\\"to\\\",er.rel_type AS relType").WithArgs("entity-a", "entity-a").
		WillReturnRows(sqlmock.NewRows([]string{"from", "to", "relType", "source", "confidence", "validFrom", "validTo"}).
			AddRow("entity-a", "entity-b", "owns", "mem-1", 0.9, int64(1), nil))
	f.sql.ExpectQuery("SELECT mem.type,COUNT\\(DISTINCT mem.id\\) AS n").WithArgs("entity-a").
		WillReturnRows(sqlmock.NewRows([]string{"type", "n"}).AddRow("fact", int64(2)))
	f.sql.ExpectQuery("SELECT mem.id,mem.type,mem.content,mem.version,mem.status,mem.updated_at AS updatedAt").WithArgs("entity-a").
		WillReturnRows(sqlmock.NewRows([]string{"id", "type", "content", "version", "status", "updatedAt"}).
			AddRow("mem-1", "fact", "Project A owns B", 3, "active", int64(7)))
	value, err := f.m.executeMemoryAction(operatorCtx, "main", "memory.entity.get", map[string]any{"id": " entity-a "})
	if err != nil {
		t.Fatal(err)
	}
	result := value.(map[string]any)
	if result["entity"].(map[string]any)["id"] != "entity-a" || len(result["relations"].([]map[string]any)) != 1 ||
		result["memoryCounts"].(map[string]int64)["fact"] != 2 || result["recent"].([]map[string]any)[0]["id"] != "mem-1" {
		t.Fatalf("entity detail projection = %#v", result)
	}

	missing := unitLoop(t)
	missing.m.memory = &sol30MemoryPort{}
	missing.sql.ExpectQuery("SELECT id,kind,name,canonical_name AS canonicalName").WithArgs("absent").
		WillReturnRows(sqlmock.NewRows([]string{"id"}))
	_, err = missing.m.executeMemoryAction(operatorCtx, "main", "memory.entity.get", map[string]any{"id": "absent"})
	var actionErr *actionError
	if !errors.As(err, &actionErr) || actionErr.Status != http.StatusNotFound {
		t.Fatalf("missing entity was not reported as not found: %v", err)
	}
}

func TestUnitM20ToolEntityReadUsesVisibleScopeForEntityRelationsCountsAndRecentRows(t *testing.T) {
	queryArgs := []driver.Value{"entity-a", "reviewer", "agent:reviewer", "domain:session-child", "domain:agent-reviewer", "reviewer", "agent:reviewer", "domain:session-child"}
	relationArgs := []driver.Value{"entity-a", "entity-a", "entity-a", "reviewer", "agent:reviewer", "domain:session-child", "domain:agent-reviewer", "reviewer", "agent:reviewer", "domain:session-child"}
	countArgs := []driver.Value{"entity-a", "domain:session-child", "domain:agent-reviewer", "reviewer", "agent:reviewer", "domain:session-child"}
	expectEntityRead := func(f loopFixture, stopAt string) {
		f.m.memory = &sol30MemoryPort{}
		f.m.sessions = sol30SessionAdmin{&sol30SessionPort{rows: []coresession.Session{{ID: "child", OwnerAgentID: "reviewer"}}}}
		entityRows := sqlmock.NewRows([]string{"id", "kind", "name", "canonicalName", "ownerAgent", "status", "createdAt", "updatedAt"}).
			AddRow("entity-a", "project", "A", "a", "reviewer", "active", int64(1), int64(2))
		if stopAt == "entity" {
			f.sql.ExpectQuery("SELECT id,kind,name,canonical_name AS canonicalName").WithArgs(queryArgs...).WillReturnError(errors.New("entity select failed"))
			return
		}
		f.sql.ExpectQuery("SELECT id,kind,name,canonical_name AS canonicalName").WithArgs(queryArgs...).WillReturnRows(entityRows)
		relationColumns := []string{"from", "to", "relType", "source", "confidence", "validFrom", "validTo"}
		if stopAt == "relations" {
			f.sql.ExpectQuery("FROM entity_relations er WHERE").WithArgs(relationArgs...).WillReturnError(errors.New("relation select failed"))
			return
		}
		f.sql.ExpectQuery("FROM entity_relations er WHERE").WithArgs(relationArgs...).
			WillReturnRows(sqlmock.NewRows(relationColumns).AddRow("entity-a", "entity-b", "owns", "mem-1", 0.9, int64(1), nil))
		if stopAt == "counts" {
			f.sql.ExpectQuery("SELECT mem.type,COUNT\\(DISTINCT mem.id\\) AS n").WithArgs(countArgs...).WillReturnError(errors.New("counts select failed"))
			return
		}
		f.sql.ExpectQuery("SELECT mem.type,COUNT\\(DISTINCT mem.id\\) AS n").WithArgs(countArgs...).
			WillReturnRows(sqlmock.NewRows([]string{"type", "n"}).AddRow("fact", int64(2)))
		if stopAt == "recent" {
			f.sql.ExpectQuery("SELECT mem.id,mem.type,mem.content,mem.version,mem.status,mem.updated_at AS updatedAt").
				WithArgs(countArgs...).WillReturnError(errors.New("recent select failed"))
			return
		}
		f.sql.ExpectQuery("SELECT mem.id,mem.type,mem.content,mem.version,mem.status,mem.updated_at AS updatedAt").
			WithArgs(countArgs...).WillReturnRows(sqlmock.NewRows([]string{"id", "type", "content", "version", "status", "updatedAt"}).
			AddRow("mem-1", "fact", []byte("visible memory"), 3, "active", int64(7)))
	}

	f := unitLoop(t)
	expectEntityRead(f, "success")
	value, err := f.m.executeMemoryAction(t.Context(), "child", "memory.entity.get", map[string]any{"id": "entity-a"})
	if err != nil {
		t.Fatal(err)
	}
	data := value.(map[string]any)
	if data["entity"].(map[string]any)["id"] != "entity-a" || len(data["relations"].([]map[string]any)) != 1 ||
		data["memoryCounts"].(map[string]int64)["fact"] != 2 || data["recent"].([]map[string]any)[0]["content"] != "visible memory" {
		t.Fatalf("session-scoped entity projection = %#v", data)
	}

	for _, stage := range []string{"entity", "relations", "counts", "recent"} {
		t.Run(stage+"_failure", func(t *testing.T) {
			f := unitLoop(t)
			expectEntityRead(f, stage)
			_, err := f.m.executeMemoryAction(t.Context(), "child", "memory.entity.get", map[string]any{"id": "entity-a"})
			var actionErr *actionError
			if !errors.As(err, &actionErr) || actionErr.Status != http.StatusInternalServerError {
				t.Fatalf("%s projection failure = %v", stage, err)
			}
		})
	}
}

func TestUnitM20AgentPersonaUsesRestrictedSessionOwnerPort(t *testing.T) {
	port := &sol30SessionPort{rows: []coresession.Session{{ID: "owned", OwnerAgentID: "simo"}}}
	m := &Module{sessions: sol30SessionAdmin{port}}
	data, err := m.executeMemoryAction(t.Context(), "owned", "agent.persona", map[string]any{"agentId": "reviewer"})
	if err != nil || data.(coresession.Session).OwnerAgentID != "reviewer" || !reflect.DeepEqual(port.calls, []string{"get:owned"}) {
		t.Fatalf("persona action did not use the current owner endpoint semantics: data=%#v err=%v calls=%v", data, err, port.calls)
	}
	_, err = m.executeMemoryAction(t.Context(), "owned", "agent.persona", map[string]any{"agentId": "retired"})
	var actionErr *actionError
	if !errors.As(err, &actionErr) || actionErr.Status != http.StatusBadRequest || len(port.calls) != 1 {
		t.Fatalf("unknown agent reached owner port: err=%v calls=%v", err, port.calls)
	}
	_, err = m.executeMemoryAction(t.Context(), "owned", "agent.persona", map[string]any{"agentId": " "})
	if !errors.As(err, &actionErr) || actionErr.Status != http.StatusBadRequest || len(port.calls) != 1 {
		t.Fatalf("empty agent id reached owner port: err=%v calls=%v", err, port.calls)
	}

	missing := &Module{sessions: sol30SessionAdmin{&sol30SessionPort{}}}
	_, err = missing.executeMemoryAction(t.Context(), "missing", "agent.persona", map[string]any{"agentId": "researcher"})
	if !errors.As(err, &actionErr) || actionErr.Status != http.StatusNotFound {
		t.Fatalf("missing session error = %v", err)
	}

	for _, tc := range []struct {
		name string
		err  error
		code int
	}{
		{name: "archived session", err: coresession.ErrArchived, code: http.StatusConflict},
		{name: "invalid owner", err: fmt.Errorf("%w: unknown", errors.New("会话参数非法")), code: http.StatusBadRequest},
		{name: "storage failure", err: errors.New("storage detail"), code: http.StatusInternalServerError},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := &Module{sessions: sol30SessionAdmin{&sol30SessionPort{rows: []coresession.Session{{ID: "owned"}}, err: tc.err}}}
			_, err := m.executeMemoryAction(t.Context(), "owned", "agent.persona", map[string]any{"agentId": "reviewer"})
			var actionErr *actionError
			if !errors.As(err, &actionErr) || actionErr.Status != tc.code {
				t.Fatalf("owner action error = %v, want status %d", err, tc.code)
			}
		})
	}
	unsupported := &Module{}
	_, err = unsupported.executeMemoryAction(t.Context(), "owned", "agent.persona", map[string]any{"agentId": "reviewer"})
	if !errors.As(err, &actionErr) || actionErr.Status != http.StatusNotImplemented {
		t.Fatalf("unsupported owner port error = %v", err)
	}
	_, err = unsupported.executeMemoryAction(t.Context(), "main", "memory.unknown", nil)
	if !errors.As(err, &actionErr) || actionErr.Status != http.StatusNotImplemented {
		t.Fatalf("unknown memory action error = %v", err)
	}
	if got := memoryActionStringArray("not-json"); len(got) != 0 {
		t.Fatalf("malformed reference list was not safely projected: %v", got)
	}
}

func TestUnitM20AgentPersonaToolCannotChooseAnotherSession(t *testing.T) {
	port := &sol30SessionPort{rows: []coresession.Session{{ID: "current", OwnerAgentID: "simo"}, {ID: "other", OwnerAgentID: "builder"}}}
	m := &Module{sessions: sol30SessionAdmin{port}}
	_, err := m.executeMemoryAction(t.Context(), "current", "agent.persona", map[string]any{"id": "other", "agentId": "reviewer"})
	var actionErr *actionError
	if !errors.As(err, &actionErr) || actionErr.Status != http.StatusForbidden || len(port.calls) != 0 {
		t.Fatalf("tool selected another session owner: err=%v calls=%v", err, port.calls)
	}
	operatorCtx := context.WithValue(t.Context(), localDecisionKey{}, true)
	if _, err := m.executeMemoryAction(operatorCtx, "current", "agent.persona", map[string]any{"id": "other", "agentId": "reviewer"}); err != nil {
		t.Fatalf("local operator lost existing explicit session selection: %v", err)
	}
	if !reflect.DeepEqual(port.calls, []string{"get:other"}) {
		t.Fatalf("operator-selected target did not reach existing owner route: %v", port.calls)
	}
}
