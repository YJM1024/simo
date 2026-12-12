package memory

import (
	"errors"
	"testing"

	corememory "simo/internal/core/memory"
)

func TestUnitMemoryActionsFilterByCallerBeforeSelectingOwnerPage(t *testing.T) {
	m, mock, _ := sol95Module(t)
	filter := corememory.ItemFilter{SessionID: "child", AgentID: "agent:reviewer", OwnerAgent: "builder", Scopes: "domain:,global", Status: "active", Query: "cost 10%", Limit: 1}
	unavailable := errors.New("visibility unavailable")
	sol30Query(mock, "SELECT id FROM entities WHERE status<>'active'", "reviewer", "agent:reviewer").WillReturnError(unavailable)
	if out, err := m.Items(t.Context(), filter); !errors.Is(err, unavailable) || out != nil {
		t.Fatalf("visibility unavailable returned %v %v", out, err)
	}
	sol30Query(mock, "SELECT id FROM entities WHERE status<>'active'", "reviewer", "agent:reviewer").WillReturnRows(sol30Rows("id")).RowsWillBeClosed()
	sol30Query(mock, "m.owner_agent IN (?,?)) AND instr(lower(content), lower(?)) > 0 AND status = ? ORDER BY updated_at DESC LIMIT ?",
		"domain:%", "global", true, "reviewer", "agent:reviewer", "domain:session-child", "global", "domain:session-child", "domain:agent-reviewer", "builder", "agent:builder", "cost 10%", "active", 1).WillReturnRows(sol30Rows(sol30ItemCols)).RowsWillBeClosed()
	if out, err := m.Items(t.Context(), filter); err != nil || len(out) != 0 {
		t.Fatalf("empty filtered page = %v %v", out, err)
	}
}
