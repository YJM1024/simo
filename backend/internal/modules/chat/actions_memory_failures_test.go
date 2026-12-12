package chat

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	corememory "simo/internal/core/memory"
	coresession "simo/internal/core/session"
)

type m20ConflictMemoryPort struct {
	*sol30MemoryPort
	conflicts []corememory.Conflict
}

func (p *m20ConflictMemoryPort) Conflicts(ctx context.Context) ([]corememory.Conflict, error) {
	return p.conflicts, p.err
}

func expectM20MemoryGetFixture(f loopFixture, canonicalRefs, conflictsWith string, scoped bool) {
	query := f.sql.ExpectQuery("SELECT m.id,m.type,m.sub_type AS subType,m.owner_agent AS ownerAgent")
	if scoped {
		query.WithArgs("target", "domain:session-child", "domain:agent-reviewer", "reviewer", "agent:reviewer", "domain:session-child")
	} else {
		query.WithArgs("target")
	}
	query.WillReturnRows(sqlmock.NewRows([]string{"id", "canonicalRefs", "conflictsWith", "rawRefs", "scope"}).
		AddRow("target", canonicalRefs, conflictsWith, `[]`, "global"))
}

func assertM20ActionInternal(t *testing.T, data any, err error) {
	t.Helper()
	if data != nil {
		t.Fatalf("failed projection returned partial data: %#v", data)
	}
	var actionErr *actionError
	if !errors.As(err, &actionErr) || actionErr.Status != http.StatusInternalServerError || actionErr.Code != "ACTION_INTERNAL" {
		t.Fatalf("expected sanitized internal action error, got %v", err)
	}
	if strings.Contains(actionErr.Message, "private SQL diagnostic") {
		t.Fatalf("storage diagnostics escaped the action error: %v", err)
	}
}

func TestUnitM20MemoryGetFailsClosedOnRelatedReadFailures(t *testing.T) {
	toolContext := t.Context()
	owner := sol30SessionAdmin{&sol30SessionPort{rows: []coresession.Session{{ID: "child", OwnerAgentID: "reviewer"}}}}
	tests := []struct {
		name  string
		setup func(loopFixture)
		ctx   context.Context
	}{
		{
			name: "canonical visibility",
			ctx:  toolContext,
			setup: func(f loopFixture) {
				f.m.sessions = owner
				expectM20MemoryGetFixture(f, `["canonical"]`, `[]`, true)
				f.sql.ExpectQuery("SELECT c.id FROM canonical_units c WHERE c.id IN").
					WithArgs("canonical", "child").WillReturnError(errors.New("private SQL diagnostic"))
			},
		},
		{
			name: "conflict visibility",
			ctx:  toolContext,
			setup: func(f loopFixture) {
				f.m.sessions = owner
				expectM20MemoryGetFixture(f, `[]`, `["related"]`, true)
				f.sql.ExpectQuery("SELECT m.id FROM memories m WHERE m.id IN").
					WithArgs("related", "domain:session-child", "domain:agent-reviewer", "reviewer", "agent:reviewer", "domain:session-child").
					WillReturnError(errors.New("private SQL diagnostic"))
			},
		},
		{
			name: "entity references",
			ctx:  context.WithValue(t.Context(), localDecisionKey{}, true),
			setup: func(f loopFixture) {
				expectM20MemoryGetFixture(f, `[]`, `[]`, false)
				f.sql.ExpectQuery("SELECT entity_id AS entityId FROM memory_entities WHERE memory_id=").
					WithArgs("target").WillReturnError(errors.New("private SQL diagnostic"))
			},
		},
		{
			name: "history",
			ctx:  context.WithValue(t.Context(), localDecisionKey{}, true),
			setup: func(f loopFixture) {
				expectM20MemoryGetFixture(f, `[]`, `[]`, false)
				f.sql.ExpectQuery("SELECT entity_id AS entityId FROM memory_entities WHERE memory_id=").
					WithArgs("target").WillReturnRows(sqlmock.NewRows([]string{"entityId"}))
				f.sql.ExpectQuery("SELECT version,content,status,created_at AS createdAt FROM memory_item_history").
					WithArgs("target").WillReturnError(errors.New("private SQL diagnostic"))
			},
		},
		{
			name: "attribution",
			ctx:  context.WithValue(t.Context(), localDecisionKey{}, true),
			setup: func(f loopFixture) {
				expectM20MemoryGetFixture(f, `[]`, `[]`, false)
				f.sql.ExpectQuery("SELECT entity_id AS entityId FROM memory_entities WHERE memory_id=").
					WithArgs("target").WillReturnRows(sqlmock.NewRows([]string{"entityId"}))
				f.sql.ExpectQuery("SELECT version,content,status,created_at AS createdAt FROM memory_item_history").
					WithArgs("target").WillReturnRows(sqlmock.NewRows([]string{"version", "content", "status", "createdAt"}))
				f.sql.ExpectQuery("SELECT attributed_to AS attributedTo,stance,confidence,source FROM attribution").
					WithArgs("target").WillReturnError(errors.New("private SQL diagnostic"))
			},
		},
		{
			name: "conflicts",
			ctx:  context.WithValue(t.Context(), localDecisionKey{}, true),
			setup: func(f loopFixture) {
				expectM20MemoryGetFixture(f, `[]`, `[]`, false)
				f.sql.ExpectQuery("SELECT entity_id AS entityId FROM memory_entities WHERE memory_id=").
					WithArgs("target").WillReturnRows(sqlmock.NewRows([]string{"entityId"}))
				f.sql.ExpectQuery("SELECT version,content,status,created_at AS createdAt FROM memory_item_history").
					WithArgs("target").WillReturnRows(sqlmock.NewRows([]string{"version", "content", "status", "createdAt"}))
				f.sql.ExpectQuery("SELECT attributed_to AS attributedTo,stance,confidence,source FROM attribution").
					WithArgs("target").WillReturnRows(sqlmock.NewRows([]string{"attributedTo", "stance", "confidence", "source"}))
				f.sql.ExpectQuery("SELECT id,type,memory_a AS memoryA,memory_b AS memoryB,status,reason,created_at AS createdAt FROM conflicts").
					WithArgs("target", "target").WillReturnError(errors.New("private SQL diagnostic"))
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			f := unitLoop(t)
			f.m.memory = &sol30MemoryPort{}
			tc.setup(f)
			data, err := f.m.executeMemoryGetAction(tc.ctx, "child", map[string]any{"id": "target"})
			assertM20ActionInternal(t, data, err)
		})
	}
}

func TestUnitM20LegacyMemoryActionsSanitizeProjectionFailures(t *testing.T) {
	operator := context.WithValue(t.Context(), localDecisionKey{}, true)
	t.Run("entity list", func(t *testing.T) {
		f := unitLoop(t)
		f.m.memory = &sol30MemoryPort{}
		f.sql.ExpectQuery("SELECT e.id,e.kind,e.name,e.canonical_name AS canonicalName").
			WillReturnError(errors.New("private SQL diagnostic"))
		data, err := f.m.executeLegacyMemoryReadAction(t.Context(), "child", "memory.entities", map[string]any{"kind": "project"})
		assertM20ActionInternal(t, data, err)
	})
	t.Run("graph root", func(t *testing.T) {
		f := unitLoop(t)
		f.m.memory = &sol30MemoryPort{}
		f.sql.ExpectQuery("SELECT id,kind,name,canonical_name AS canonicalName").
			WillReturnError(errors.New("private SQL diagnostic"))
		data, err := f.m.executeLegacyMemoryReadAction(t.Context(), "child", "memory.graph", map[string]any{"entityId": "entity"})
		assertM20ActionInternal(t, data, err)
	})
	t.Run("pyramid root", func(t *testing.T) {
		f := unitLoop(t)
		f.m.memory = &sol30MemoryPort{}
		f.sql.ExpectQuery("SELECT id,kind,name,canonical_name AS canonicalName").
			WillReturnError(errors.New("private SQL diagnostic"))
		data, err := f.m.executeLegacyMemoryReadAction(t.Context(), "child", "memory.pyramid", map[string]any{"entityId": "entity"})
		assertM20ActionInternal(t, data, err)
	})
	t.Run("operator pyramid source", func(t *testing.T) {
		f := unitLoop(t)
		f.m.memory = &sol30MemoryPort{err: errors.New("private SQL diagnostic")}
		data, err := f.m.executeLegacyMemoryReadAction(operator, "child", "memory.pyramid", map[string]any{"entityId": "entity"})
		assertM20ActionInternal(t, data, err)
	})
	t.Run("tool pyramid source", func(t *testing.T) {
		f := unitLoop(t)
		f.m.memory = &sol30MemoryPort{}
		f.m.sessions = sol30SessionAdmin{&sol30SessionPort{rows: []coresession.Session{{ID: "child", OwnerAgentID: "reviewer"}}}}
		expectM20ReadableEntity(t, f)
		f.sql.ExpectQuery("SELECT p.id,p.level,p.view,p.text,p.coverage,p.status FROM pyramid_nodes").
			WithArgs("entity", 0, "what_happened", "domain:session-child", "domain:agent-reviewer", "reviewer", "agent:reviewer", "domain:session-child").
			WillReturnError(errors.New("private SQL diagnostic"))
		data, err := f.m.executeLegacyMemoryReadAction(t.Context(), "child", "memory.pyramid", map[string]any{"entityId": "entity"})
		assertM20ActionInternal(t, data, err)
	})
	t.Run("scope counts", func(t *testing.T) {
		f := unitLoop(t)
		f.m.memory = &sol30MemoryPort{}
		f.sql.ExpectQuery("SELECT m.legacy_scope AS scope,COUNT\\(\\*\\) AS count FROM memories m WHERE").
			WillReturnError(errors.New("private SQL diagnostic"))
		data, err := f.m.executeLegacyMemoryReadAction(t.Context(), "child", "memory.traverse", nil)
		assertM20ActionInternal(t, data, err)
	})
	t.Run("conflict service", func(t *testing.T) {
		f := unitLoop(t)
		f.m.memory = &sol30MemoryPort{err: errors.New("private SQL diagnostic")}
		data, err := f.m.executeLegacyMemoryReadAction(t.Context(), "child", "memory.conflicts", nil)
		assertM20ActionInternal(t, data, err)
	})
	t.Run("conflict visibility", func(t *testing.T) {
		f := unitLoop(t)
		f.m.memory = &m20ConflictMemoryPort{
			sol30MemoryPort: &sol30MemoryPort{},
			conflicts:       []corememory.Conflict{{Items: []corememory.Item{{ID: "memory-a"}, {ID: "memory-b"}}}},
		}
		f.m.sessions = sol30SessionAdmin{&sol30SessionPort{rows: []coresession.Session{{ID: "child", OwnerAgentID: "reviewer"}}}}
		f.sql.ExpectQuery("SELECT m.id FROM memories m WHERE m.id IN").
			WithArgs("memory-a", "memory-b", "domain:session-child", "domain:agent-reviewer", "reviewer", "agent:reviewer", "domain:session-child").
			WillReturnError(errors.New("private SQL diagnostic"))
		data, err := f.m.executeLegacyMemoryReadAction(t.Context(), "child", "memory.conflicts", nil)
		assertM20ActionInternal(t, data, err)
	})
}

func expectM20ReadableEntity(t *testing.T, f loopFixture) {
	t.Helper()
	f.sql.ExpectQuery("SELECT id,kind,name,canonical_name AS canonicalName").
		WithArgs("entity", "reviewer", "agent:reviewer", "domain:session-child", "domain:agent-reviewer", "reviewer", "agent:reviewer", "domain:session-child").
		WillReturnRows(sqlmock.NewRows([]string{"id", "kind", "name", "canonicalName", "ownerAgent", "status", "createdAt", "updatedAt"}).
			AddRow("entity", "project", "Entity", "entity", "simo", "active", int64(1), int64(2)))
	f.sql.ExpectQuery("SELECT er.from_entity AS \\\"from\\\",er.to_entity AS \\\"to\\\",er.rel_type AS relType").
		WithArgs("entity", "entity", "entity", "reviewer", "agent:reviewer", "domain:session-child", "domain:agent-reviewer", "reviewer", "agent:reviewer", "domain:session-child").WillReturnRows(sqlmock.NewRows([]string{"from", "to", "relType", "source", "confidence", "validFrom", "validTo"}))
	f.sql.ExpectQuery("SELECT mem.type,COUNT\\(DISTINCT mem.id\\) AS n").
		WithArgs("entity", "domain:session-child", "domain:agent-reviewer", "reviewer", "agent:reviewer", "domain:session-child").WillReturnRows(sqlmock.NewRows([]string{"type", "n"}))
	f.sql.ExpectQuery("SELECT mem.id,mem.type,mem.content,mem.version,mem.status,mem.updated_at AS updatedAt").
		WithArgs("entity", "domain:session-child", "domain:agent-reviewer", "reviewer", "agent:reviewer", "domain:session-child").WillReturnRows(sqlmock.NewRows([]string{"id", "type", "content", "version", "status", "updatedAt"}))
}
