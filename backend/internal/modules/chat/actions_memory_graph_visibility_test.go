package chat

import (
	"context"
	"database/sql/driver"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	corememory "simo/internal/core/memory"
	coresession "simo/internal/core/session"
)

type m20GraphProjectionMemory struct {
	*sol30MemoryPort
	graph map[string]any
}

func (p *m20GraphProjectionMemory) MemoryGraph(context.Context, string, int) (map[string]any, error) {
	return p.graph, nil
}

func TestUnitM20ToolGraphKeepsVisibleNodesAndDropsHiddenEdges(t *testing.T) {
	f := unitLoop(t)
	f.m.memory = &m20GraphProjectionMemory{
		sol30MemoryPort: &sol30MemoryPort{},
		graph: map[string]any{
			"nodes": []map[string]any{
				{"id": "root", "name": "Current project"},
				{"id": "shared", "name": "Shared entity"},
				{"id": "private", "name": "Sibling private entity"},
			},
			"edges": []map[string]any{
				{"from": "root", "to": "shared", "relType": "related"},
				{"from": "root", "to": "private", "relType": "private-link"},
				{"from": "private", "to": "shared", "relType": "private-source"},
			},
		},
	}
	f.m.sessions = sol30SessionAdmin{&sol30SessionPort{rows: []coresession.Session{{ID: "child", OwnerAgentID: "reviewer"}}}}

	expectVisible := func(id string, allowed bool) {
		t.Helper()
		entity := sqlmock.NewRows([]string{"id", "kind", "name", "canonicalName", "ownerAgent", "status", "createdAt", "updatedAt"})
		if allowed {
			entity.AddRow(id, "project", id, id, "reviewer", "active", int64(1), int64(2))
		}
		args := []driver.Value{id, "reviewer", "agent:reviewer", "domain:session-child", "domain:agent-reviewer", "reviewer", "agent:reviewer", "domain:session-child"}
		f.sql.ExpectQuery("SELECT id,kind,name,canonical_name AS canonicalName").WithArgs(args...).WillReturnRows(entity)
		if !allowed {
			return
		}
		f.sql.ExpectQuery("SELECT er.from_entity AS \\\"from\\\",er.to_entity AS \\\"to\\\",er.rel_type AS relType").
			WithArgs(id, id, id, "reviewer", "agent:reviewer", "domain:session-child", "domain:agent-reviewer", "reviewer", "agent:reviewer", "domain:session-child").
			WillReturnRows(sqlmock.NewRows([]string{"from", "to", "relType", "source", "confidence", "validFrom", "validTo"}))
		f.sql.ExpectQuery("SELECT mem.type,COUNT\\(DISTINCT mem.id\\) AS n").
			WithArgs(id, "domain:session-child", "domain:agent-reviewer", "reviewer", "agent:reviewer", "domain:session-child").
			WillReturnRows(sqlmock.NewRows([]string{"type", "n"}))
		f.sql.ExpectQuery("SELECT mem.id,mem.type,mem.content,mem.version,mem.status,mem.updated_at AS updatedAt").
			WithArgs(id, "domain:session-child", "domain:agent-reviewer", "reviewer", "agent:reviewer", "domain:session-child").
			WillReturnRows(sqlmock.NewRows([]string{"id", "type", "content", "version", "status", "updatedAt"}))
	}

	// The root is checked before asking the memory provider for the graph. Each
	// returned node is then rechecked independently; the private node is absent.
	expectVisible("root", true)
	expectVisible("root", true)
	expectVisible("shared", true)
	expectVisible("private", false)
	value, err := f.m.executeLegacyMemoryReadAction(t.Context(), "child", "memory.graph", map[string]any{"entityId": "root", "depth": 2})
	if err != nil {
		t.Fatal(err)
	}
	graph := value.(map[string]any)
	nodes := graph["nodes"].([]map[string]any)
	edges := graph["edges"].([]map[string]any)
	if len(nodes) != 2 || nodes[0]["id"] != "root" || nodes[1]["id"] != "shared" {
		t.Fatalf("graph returned non-visible nodes: %#v", nodes)
	}
	if len(edges) != 1 || edges[0]["from"] != "root" || edges[0]["to"] != "shared" {
		t.Fatalf("graph returned an edge touching hidden data: %#v", edges)
	}
	if err := f.sql.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

var _ corememory.Service = (*m20GraphProjectionMemory)(nil)
