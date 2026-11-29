package memory

import (
	"database/sql/driver"
	"errors"
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
)

const sol95ListCols = "id type subtype owner assertion attributed fact_key content canonical_refs source authority confidence status version layer importance strength valid_from valid_until kind scope conflict_refs raw_refs created_at updated_at"

func sol95V3Item(id, status string) []driver.Value {
	return []driver.Value{id, "semantic", "fact", "agent:keeper", "opinion", "user", "", "海报用蓝色", `["can-1"]`,
		"conversation", "inferred", .62, status, 4, 1, 7, 3.0, 200, 0, "fact", "task:branding", `["mem-old"]`, `["raw:9"]`, 200, 310}
}

func sol95ItemPage(mock sqlmock.Sqlmock, filter, order string, n, offset int, args ...driver.Value) (*sqlmock.ExpectedQuery, *sqlmock.ExpectedQuery) {
	count := sol30Query(mock, "SELECT COUNT(*) FROM memories m WHERE "+filter, args...)
	rows := sol30Query(mock, "FROM memories m WHERE "+filter+" ORDER BY "+order+" LIMIT ? OFFSET ?", append(args, n, offset)...)
	return count, rows
}

func sol95Projection(t *testing.T, m *Module, path string) map[string]any {
	t.Helper()
	w, body := memoryRequest(t, m, http.MethodGet, path, "")
	if w.Code != 200 || body["ok"] != true {
		t.Fatalf("GET %s returned %d %s", path, w.Code, w.Body.String())
	}
	return body
}

func sol95ProjectionError(t *testing.T, m *Module, path string, status int, message string) {
	t.Helper()
	w, body := memoryRequest(t, m, http.MethodGet, path, "")
	if w.Code != status || body["ok"] != false || body["error"] != message || body["items"] != nil || body["item"] != nil {
		t.Fatalf("GET %s returned %d %s, want %d %q", path, w.Code, w.Body.String(), status, message)
	}
}

func sol95Objects(t *testing.T, body map[string]any, field string) []map[string]any {
	t.Helper()
	items, ok := body[field].([]any)
	if !ok {
		t.Fatalf("%s is not a JSON array: %#v", field, body[field])
	}
	objects := make([]map[string]any, 0, len(items))
	for _, item := range items {
		obj, ok := item.(map[string]any)
		if !ok {
			t.Fatalf("%s contains a non-object: %#v", field, item)
		}
		objects = append(objects, obj)
	}
	return objects
}

func TestUnitSol95V3MemoryListSharesFiltersBetweenCountAndPage(t *testing.T) {
	m, mock, _ := sol95Module(t)
	filters := url.Values{
		"asOf": {"500"}, "q": {" 蓝色 "}, "scope": {"task:,domain:art"},
		"subType": {"fact"}, "type": {"semantic"}, "includeDisputed": {"true"}, "layer": {"1"},
		"entityId": {" poster "}, "sort": {"score"}, "limit": {"200"}, "offset": {"2"},
	}
	filter := "1=1 AND m.valid_from<=? AND (m.valid_until=0 OR m.valid_until>?) AND m.content LIKE ? " +
		"AND (m.legacy_scope LIKE ? OR m.legacy_scope=?) AND m.sub_type=? AND m.type = ? AND m.status IN ('active','disputed') " +
		"AND m.layer = ? AND m.id IN (SELECT memory_id FROM memory_entities WHERE entity_id = ?)"
	count, page := sol95ItemPage(mock, filter, "m.importance DESC,m.strength DESC,m.updated_at DESC,m.id ASC", 100, 2,
		500, 500, "%蓝色%", "task:%", "domain:art", "fact", "semantic", 1, "poster")
	count.WillReturnRows(sol30Rows("count").AddRow(5))
	page.WillReturnRows(sol30Rows(sol95ListCols).
		AddRow(sol95V3Item("m-disputed", "disputed")...).
		AddRow(sol95V3Item("m-active", "active")...)).RowsWillBeClosed()
	sol30Query(mock, "WHERE memory_id IN (?,?) ORDER BY memory_id,entity_id", "m-disputed", "m-active").
		WillReturnRows(sol30Rows("memory_id entity_id").AddRow("m-active", "poster").
			AddRow("m-disputed", "artist").AddRow("m-disputed", "poster")).RowsWillBeClosed()

	body := sol95Projection(t, m, "/api/memory/items?"+filters.Encode())
	items := sol95Objects(t, body, "items")
	if body["total"] != float64(5) || len(items) != 2 || items[1]["id"] != "m-active" || items[1]["status"] != "active" {
		t.Fatalf("paginated v3 feed %#v", body)
	}
	item := items[0]
	if item["id"] != "m-disputed" || item["status"] != "disputed" || item["ownerAgent"] != "agent:keeper" ||
		item["version"] != float64(4) || item["strength"] != float64(3) || item["scope"] != "task:branding" ||
		item["assertion"] != "opinion" || item["attributedTo"] != "user" ||
		!reflect.DeepEqual(item["rawRefs"], []any{"raw:9"}) || !reflect.DeepEqual(item["canonicalRefs"], []any{"can-1"}) ||
		!reflect.DeepEqual(item["conflictsWith"], []any{"mem-old"}) || !reflect.DeepEqual(item["entityRefs"], []any{"artist", "poster"}) {
		t.Fatalf("item projection %#v", item)
	}
}

func TestUnitSol95V3MemoryListReportsPartialStoreFailures(t *testing.T) {
	for _, stage := range []string{"count", "items query", "items scan", "items cursor", "references query", "references scan", "references cursor"} {
		t.Run(stage, func(t *testing.T) {
			m, mock, _ := sol95Module(t)
			down := errors.New("page backend failure")
			const filter = "1=1 AND m.layer = ?"
			count := sol30Query(mock, "SELECT COUNT(*) FROM memories m WHERE "+filter, 0)
			if stage == "count" {
				count.WillReturnError(down)
			} else {
				count.WillReturnRows(sol30Rows("count").AddRow(1))
				page := sol30Query(mock, "FROM memories m WHERE "+filter+" ORDER BY m.layer,m.updated_at DESC,m.id ASC LIMIT ? OFFSET ?", 0, 20, 0)
				rows := sol30Rows(sol95ListCols)
				item := sol95V3Item("m", "retracted")
				switch stage {
				case "items query":
					page.WillReturnError(down)
				case "items scan":
					item[0] = nil
					page.WillReturnRows(rows.AddRow(item...)).RowsWillBeClosed()
				case "items cursor":
					page.WillReturnRows(rows.AddRow(item...).RowError(0, down)).RowsWillBeClosed()
				default:
					page.WillReturnRows(rows.AddRow(item...)).RowsWillBeClosed()
					ref := sol30Query(mock, "WHERE memory_id IN (?) ORDER BY memory_id,entity_id", "m")
					switch stage {
					case "references query":
						ref.WillReturnError(down)
					case "references scan":
						ref.WillReturnRows(sol30Rows("memory_id entity_id").AddRow("m", nil)).RowsWillBeClosed()
					case "references cursor":
						ref.WillReturnRows(sol30Rows("memory_id entity_id").AddRow("m", "e").RowError(0, down)).RowsWillBeClosed()
					}
				}
			}
			sol95ProjectionError(t, m, "/api/memory/items?status=all&sort=layer&layer=unknown&asOf=NaN&limit=0", 500, "读取记忆条目失败")
		})
	}
}

func sol95ExpectV3DetailItem(mock sqlmock.Sqlmock, id string) {
	count, page := sol95ItemPage(mock, "m.id=?", "m.updated_at DESC,m.id ASC", 1, 0, id)
	count.WillReturnRows(sol30Rows("count").AddRow(1))
	page.WillReturnRows(sol30Rows(sol95ListCols).AddRow(sol95V3Item(id, "disputed")...)).RowsWillBeClosed()
	sol30Query(mock, "WHERE memory_id IN (?) ORDER BY memory_id,entity_id", id).
		WillReturnRows(sol30Rows("memory_id entity_id")).RowsWillBeClosed()
}

func TestUnitSol95V3DetailProjectsHistoryAttributionAndConflict(t *testing.T) {
	m, mock, _ := sol95Module(t)
	sol95ExpectV3DetailItem(mock, "mem-new")
	sol30Query(mock, "FROM memory_item_history WHERE item_id=? ORDER BY version", "mem-new").
		WillReturnRows(sol30Rows("version content status createdAt").AddRow(3, "海报用红色", "active", 170)).RowsWillBeClosed()
	sol30Query(mock, "FROM attribution WHERE memory_id=? ORDER BY created_at,id", "mem-new").
		WillReturnRows(sol30Rows("attributedTo stance confidence source").AddRow("user", "assert", .62, "canonical")).RowsWillBeClosed()
	sol30Query(mock, "FROM conflicts WHERE memory_a=? OR memory_b=? ORDER BY created_at,id", "mem-new", "mem-new").
		WillReturnRows(sol30Rows("id type memoryA memoryB status reason createdAt").
			AddRow("c-1", "fact_contradiction", "mem-old", "mem-new", "open", "different colors", 280)).RowsWillBeClosed()

	body := sol95Projection(t, m, "/api/memory/items/mem-new?status=active&scope=global&offset=50")
	item := body["item"].(map[string]any)
	history, attrs, conflicts := sol95Objects(t, body, "history"), sol95Objects(t, body, "attribution"), sol95Objects(t, body, "conflicts")
	if item["id"] != "mem-new" || item["status"] != "disputed" || !reflect.DeepEqual(item["entityRefs"], []any{}) ||
		!reflect.DeepEqual(body["canonicalRefs"], []any{"can-1"}) ||
		len(history) != 1 || history[0]["version"] != float64(3) || len(attrs) != 1 || attrs[0]["attributedTo"] != "user" ||
		len(conflicts) != 1 || conflicts[0]["memoryA"] != "mem-old" || conflicts[0]["status"] != "open" {
		t.Fatalf("versioned detail %#v", body)
	}
}

func TestUnitSol95V3DetailStopsOnMissingItemOrUnavailableSubread(t *testing.T) {
	for _, stage := range []string{"missing", "item", "history", "attribution", "conflicts"} {
		t.Run(stage, func(t *testing.T) {
			m, mock, _ := sol95Module(t)
			path := "/api/memory/items/m"
			down := errors.New("detail backend failure")
			switch stage {
			case "missing":
				count, page := sol95ItemPage(mock, "m.id=?", "m.updated_at DESC,m.id ASC", 1, 0, "m")
				count.WillReturnRows(sol30Rows("count").AddRow(0))
				page.WillReturnRows(sol30Rows(sol95ListCols)).RowsWillBeClosed()
				sol95ProjectionError(t, m, path, 404, "记忆不存在")
			case "item":
				sol30Query(mock, "SELECT COUNT(*) FROM memories m WHERE m.id=?", "m").WillReturnError(down)
				sol95ProjectionError(t, m, path, 500, "读取记忆失败")
			default:
				sol95ExpectV3DetailItem(mock, "m")
				related := []struct {
					kind, query, cols, message string
					args                       []driver.Value
				}{
					{"history", "FROM memory_item_history WHERE item_id=?", "version content", "读取记忆历史失败", []driver.Value{"m"}},
					{"attribution", "FROM attribution WHERE memory_id=?", "attributedTo", "读取记忆归属失败", []driver.Value{"m"}},
					{"conflicts", "FROM conflicts WHERE memory_a=? OR memory_b=?", "id memoryA memoryB", "读取记忆争议失败", []driver.Value{"m", "m"}},
				}
				for _, step := range related {
					read := sol30Query(mock, step.query, step.args...)
					if step.kind == stage {
						read.WillReturnError(down)
						sol95ProjectionError(t, m, path, 500, step.message)
						break
					}
					read.WillReturnRows(sol30Rows(step.cols)).RowsWillBeClosed()
				}
			}
		})
	}
}

const sol95EntityCols = "id kind name canonicalName ownerAgent status createdAt updatedAt"

func TestUnitSol95V3EntityCatalogFiltersQueryOwnerAndArchive(t *testing.T) {
	for _, archived := range []bool{false, true} {
		m, mock, _ := sol95Module(t)
		filter := "1=1 AND kind=? AND (name LIKE ? OR canonical_name LIKE ?) AND owner_agent=?"
		path := "/api/memory/entities?kind=agent&q=blu&ownerAgent=agent:keeper&offset=-4&limit=200"
		status := "active"
		if archived {
			path += "&includeArchived=true"
			status = "archived"
		} else {
			filter += " AND status='active'"
		}
		sol30Query(mock, "SELECT COUNT(*) FROM entities WHERE "+filter, "agent", "%blu%", "%blu%", "agent:keeper").
			WillReturnRows(sol30Rows("count").AddRow(3))
		sol30Query(mock, "FROM entities WHERE "+filter+" ORDER BY updated_at DESC,id LIMIT ? OFFSET ?", "agent", "%blu%", "%blu%", "agent:keeper", 20, 0).
			WillReturnRows(sol30Rows(sol95EntityCols).AddRow("e", "agent", "Blue keeper", "blu", "agent:keeper", status, 4, 8)).
			RowsWillBeClosed()
		body := sol95Projection(t, m, path)
		entities := sol95Objects(t, body, "entities")
		if body["total"] != float64(3) || len(entities) != 1 || entities[0]["canonicalName"] != "blu" ||
			entities[0]["status"] != status || entities[0]["ownerAgent"] != "agent:keeper" {
			t.Fatalf("projected entities %#v", body)
		}
	}
}

func TestUnitSol95V3EntityDetailsAndTimelineTrackActiveEvidence(t *testing.T) {
	m, mock, _ := sol95Module(t)
	sol30Query(mock, "FROM entities WHERE id=?", "e").WillReturnRows(sol30Rows(sol95EntityCols).
		AddRow("e", "project", "Release", "release", "agent:keeper", "active", 10, 30))
	sol30Query(mock, "FROM entity_relations WHERE from_entity=? OR to_entity=? ORDER BY id", "e", "e").
		WillReturnRows(sol30Rows("from to relType source confidence validFrom validTo").
			AddRow("e", "agent-1", "owned_by", "memory_scope", .95, 12, 0)).RowsWillBeClosed()
	sol30Query(mock, "m.status<>'retracted' GROUP BY m.type", "e").
		WillReturnRows(sol30Rows("type n").AddRow("semantic", 2).AddRow("norm", 1)).RowsWillBeClosed()
	sol30Query(mock, "m.status<>'retracted' ORDER BY m.updated_at DESC,m.id LIMIT 20", "e").
		WillReturnRows(sol30Rows("id type content version status updatedAt").AddRow("m-latest", "semantic", "蓝色海报", 4, "active", 30)).
		RowsWillBeClosed()
	sol30Query(mock, "FROM entity_facts WHERE subject_entity=? ORDER BY active_since ASC", "e").
		WillReturnRows(sol30Rows("key predicate qualifier active since disputed").
			AddRow("poster|color|{}", "color", "{}", "m-latest", 29, `["m-objection"]`)).RowsWillBeClosed()

	detail := sol95Projection(t, m, "/api/memory/entities/e")
	if got := detail["memoryCounts"]; !reflect.DeepEqual(got, map[string]any{"semantic": float64(2), "norm": float64(1)}) {
		t.Fatalf("grouped counts %#v", got)
	}
	relations, recent := sol95Objects(t, detail, "relations"), sol95Objects(t, detail, "recent")
	if detail["entity"].(map[string]any)["id"] != "e" || len(relations) != 1 || relations[0]["relType"] != "owned_by" ||
		relations[0]["to"] != "agent-1" || len(recent) != 1 || recent[0]["id"] != "m-latest" || recent[0]["version"] != float64(4) {
		t.Fatalf("entity projection %#v", detail)
	}
	timeline := sol95Projection(t, m, "/api/memory/entities/e/timeline")
	facts := sol95Objects(t, timeline, "facts")
	if len(facts) != 1 || facts[0]["activeMemoryId"] != "m-latest" || facts[0]["activeSince"] != float64(29) ||
		!reflect.DeepEqual(facts[0]["disputedMemoryIds"], []any{"m-objection"}) {
		t.Fatalf("timeline projection %#v", timeline)
	}
}

func TestUnitSol95V3EntityReadErrorsIdentifyFailingProjection(t *testing.T) {
	for _, stage := range []string{"catalog count", "catalog rows", "entity missing", "entity", "relations", "counts", "recent"} {
		t.Run(stage, func(t *testing.T) {
			m, mock, _ := sol95Module(t)
			down := errors.New("object index unavailable")
			if strings.HasPrefix(stage, "catalog") {
				count := sol30Query(mock, "SELECT COUNT(*) FROM entities WHERE 1=1 AND status='active'")
				if stage == "catalog count" {
					count.WillReturnError(down)
				} else {
					count.WillReturnRows(sol30Rows("count").AddRow(1))
					sol30Query(mock, "ORDER BY updated_at DESC,id LIMIT ? OFFSET ?", 20, 0).
						WillReturnRows(sol30Rows(sol95EntityCols).
							AddRow("e", "project", "Release", "release", "agent:keeper", "active", 10, 30).RowError(0, down)).
						RowsWillBeClosed()
				}
				sol95ProjectionError(t, m, "/api/memory/entities", 500, "读取实体失败")
				return
			}
			entity := sol30Query(mock, "FROM entities WHERE id=?", "e")
			switch stage {
			case "entity missing":
				entity.WillReturnRows(sol30Rows(sol95EntityCols))
				sol95ProjectionError(t, m, "/api/memory/entities/e", 404, "实体不存在")
			case "entity":
				entity.WillReturnError(down)
				sol95ProjectionError(t, m, "/api/memory/entities/e", 500, "读取实体失败")
			default:
				entity.WillReturnRows(sol30Rows(sol95EntityCols).AddRow("e", "project", "Release", "release", "agent:keeper", "active", 10, 30))
				for _, step := range []struct {
					name, query, cols, message string
					args                       []driver.Value
				}{
					{"relations", "FROM entity_relations WHERE from_entity=? OR to_entity=?", "from to", "读取实体关系失败", []driver.Value{"e", "e"}},
					{"counts", "m.status<>'retracted' GROUP BY m.type", "type n", "读取实体条目数失败", []driver.Value{"e"}},
					{"recent", "m.status<>'retracted' ORDER BY m.updated_at DESC,m.id LIMIT 20", "id type", "读取实体最近记忆失败", []driver.Value{"e"}},
				} {
					read := sol30Query(mock, step.query, step.args...)
					if step.name == stage {
						read.WillReturnError(down)
						sol95ProjectionError(t, m, "/api/memory/entities/e", 500, step.message)
						break
					}
					read.WillReturnRows(sol30Rows(step.cols)).RowsWillBeClosed()
				}
			}
		})
	}
}

func TestUnitSol95V3PyramidReadsOnlyActiveNodesInRequestedView(t *testing.T) {
	for _, tc := range []struct {
		name, suffix, query, view string
		level                     int
		args                      []driver.Value
	}{
		{"default view", "", "ORDER BY created_at DESC,id LIMIT 20", "what_happened", 0, []driver.Value{0, "what_happened"}},
		{"filtered view", "?entityId=project&level=2&view=current_state", "AND entity_id=? ORDER BY created_at DESC,id", "current_state", 2,
			[]driver.Value{2, "current_state", "project"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, mock, _ := sol95Module(t)
			sol30Query(mock, "FROM pyramid_nodes WHERE level=? AND view=? AND status='active' "+tc.query, tc.args...).
				WillReturnRows(sol30Rows("id entity level view text coverage status created_at").
					AddRow("node", "project", tc.level, tc.view, "交付留档 [mem:m@4]", .8, "active", 40)).RowsWillBeClosed()
			body := sol95Projection(t, m, "/api/memory/pyramid"+tc.suffix)
			nodes := sol95Objects(t, body, "nodes")
			if body["view"] != tc.view || body["level"] != float64(tc.level) || len(nodes) != 1 ||
				nodes[0]["text"] != "交付留档 [mem:m@4]" || nodes[0]["coverage"] != .8 || nodes[0]["entityId"] != "project" {
				t.Fatalf("pyramid projection %#v", body)
			}
		})
	}
}

func TestUnitSol95V3PyramidDiscardsIncompleteProjectionOnReadError(t *testing.T) {
	for _, stage := range []string{"query", "scan", "cursor"} {
		t.Run(stage, func(t *testing.T) {
			m, mock, _ := sol95Module(t)
			down := errors.New("pyramid unavailable")
			e := sol30Query(mock, "FROM pyramid_nodes WHERE level=? AND view=? AND status='active'", 0, "what_happened")
			rows := sol30Rows("id entity level view text coverage status created_at").
				AddRow("node", "project", 0, "what_happened", "已归档", .8, "active", 40)
			switch stage {
			case "query":
				e.WillReturnError(down)
			case "scan":
				e.WillReturnRows(rows.AddRow("bad", "project", 0, "what_happened", "损坏", nil, "active", 41)).RowsWillBeClosed()
			case "cursor":
				e.WillReturnRows(rows.AddRow("bad", "project", 0, "what_happened", "损坏", .5, "active", 41).
					RowError(1, down)).RowsWillBeClosed()
			}
			sol95ProjectionError(t, m, "/api/memory/pyramid", 500, "读取记忆金字塔失败")
		})
	}
}

func TestUnitSol95V3CanonicalExposesRawAndResolvedProvenance(t *testing.T) {
	m, mock, _ := sol95Module(t)
	sol30Query(mock, "FROM canonical_units WHERE id=?", "c").
		WillReturnRows(sol30Rows("id key text raw frame status canonicalizer_version created_at").
			AddRow("c", "project|code", "蓝鹭是项目代号", `["raw:r1","session:project"]`, `{"intent":"assert"}`, "ok", "v0.3", 110))
	sol30Query(mock, "FROM mentions WHERE canonical_id=? ORDER BY id", "c").
		WillReturnRows(sol30Rows("id entityId mentionText role resolved confidence").
			AddRow("match", "project", "蓝鹭", "subject", 1, .9).
			AddRow("missing", "", "内部称呼", "object", 0, .2)).RowsWillBeClosed()
	body := sol95Projection(t, m, "/api/memory/canonical/c")
	canonical := body["canonical"].(map[string]any)
	mentions := sol95Objects(t, body, "mentions")
	if canonical["id"] != "c" || canonical["canonicalKey"] != "project|code" || canonical["frame"] != `{"intent":"assert"}` ||
		!reflect.DeepEqual(body["rawRefs"], []any{"raw:r1", "session:project"}) || !reflect.DeepEqual(canonical["rawRefs"], body["rawRefs"]) ||
		len(mentions) != 2 || mentions[0]["resolved"] != true || mentions[0]["entityId"] != "project" || mentions[1]["resolved"] != false {
		t.Fatalf("canonical unit %#v", body)
	}
}

func TestUnitSol95V3CanonicalDistinguishesMissingFromUnavailableProvenance(t *testing.T) {
	for _, stage := range []string{"missing", "unit read", "mentions read"} {
		t.Run(stage, func(t *testing.T) {
			m, mock, _ := sol95Module(t)
			down := errors.New("canonical storage unavailable")
			unit := sol30Query(mock, "FROM canonical_units WHERE id=?", "c")
			rows := sol30Rows("id key text raw frame status canonicalizer_version created_at")
			const path = "/api/memory/canonical/c"
			switch stage {
			case "missing":
				unit.WillReturnRows(rows)
				sol95ProjectionError(t, m, path, 404, "canonical 不存在")
			case "unit read":
				unit.WillReturnError(down)
				sol95ProjectionError(t, m, path, 500, "读取记忆来源失败")
			case "mentions read":
				unit.WillReturnRows(rows.AddRow("c", "subject|name", "蓝鹭", `[]`, "{}", "ok", "v0.3", 12))
				sol30Query(mock, "FROM mentions WHERE canonical_id=?", "c").WillReturnError(down)
				sol95ProjectionError(t, m, path, 500, "读取来源实体引用失败")
			}
		})
	}
}

func TestUnitSol95V3AgentCatalogAndMemoryRecognizeBothOwnerForms(t *testing.T) {
	m, mock, _ := sol95Module(t)
	const catalog = "WHERE kind='agent' ORDER BY e.id"
	sol30Query(mock, catalog).WillReturnRows(sol30Rows("id entityId name ownerAgent status memoryCount").
		AddRow("keeper", "ent-agent-keeper", "Keeper", "agent:keeper", "active", 2)).RowsWillBeClosed()
	for range 2 {
		sol30Query(mock, "WHERE owner_agent IN(?,?) AND status<>'retracted' ORDER BY updated_at DESC,id LIMIT ?", "agent:keeper", "keeper", 20).
			WillReturnRows(sol30Rows("id type ownerAgent assertion content status").
				AddRow("m1", "semantic", "agent:keeper", "fact", "当前地址", "active").
				AddRow("m2", "semantic", "keeper", "opinion", "建议每周交付", "disputed")).RowsWillBeClosed()
	}
	agents := sol95Objects(t, sol95Projection(t, m, "/api/memory/agents"), "agents")
	if len(agents) != 1 || agents[0]["id"] != "keeper" || agents[0]["memoryCount"] != float64(2) {
		t.Fatalf("agent catalog %#v", agents)
	}
	for _, agent := range []string{"keeper", "agent:keeper"} {
		items := sol95Objects(t, sol95Projection(t, m, "/api/memory/agents/"+agent+"/memory?limit=101"), "items")
		if len(items) != 2 || items[0]["ownerAgent"] != "agent:keeper" || items[1]["ownerAgent"] != "keeper" || items[1]["status"] != "disputed" {
			t.Fatalf("owner projection %#v", items)
		}
	}
}

func TestUnitSol95V3AgentReadFailuresStayVisible(t *testing.T) {
	m, mock, _ := sol95Module(t)
	down := errors.New("agent store unavailable")
	sol30Query(mock, "WHERE kind='agent' ORDER BY e.id").WillReturnError(down)
	sol30Query(mock, "WHERE owner_agent IN(?,?) AND status<>'retracted'", "agent:keeper", "keeper", 20).WillReturnError(down)
	sol95ProjectionError(t, m, "/api/memory/agents", 500, "读取记忆智能体失败")
	sol95ProjectionError(t, m, "/api/memory/agents/keeper/memory", 500, "读取智能体记忆失败")
}
