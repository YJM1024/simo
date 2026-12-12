package main

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	corememory "simo/internal/core/memory"
)

// A disabled optional module must not expose the old database through actions.
// Restart in the same home to prove identities and provenance survive reactivation.
func TestIntegrationMemoryActionsRespectOptionalModuleAcrossRestart(t *testing.T) {
	cfg := i95IsolatedConfig(t)
	var id, entity, canonical string
	const text = "Release board notes from December"
	snapshots := map[string]any{}
	for _, step := range []string{"enabled", "disabled", "restored"} {
		if !t.Run(step, func(t *testing.T) {
			enabled := step != "disabled"
			cfg.Modules["memory"] = enabled
			site := i95OpenSite(t, cfg)
			var svc corememory.Service
			for _, registered := range site.registry.Modules() {
				if m, ok := registered.(corememory.Service); ok {
					svc = m
				}
			}
			if (svc != nil) != enabled {
				t.Fatal("module selection did not take effect")
			}
			if step == "enabled" {
				submitted, err := svc.Submit(t.Context(), corememory.Candidate{Kind: corememory.KindFact, Scope: "global", OwnerAgent: "agent:reviewer", Content: text})
				if err != nil || submitted.Outcome != "accepted" {
					t.Fatal(submitted, err)
				}
				id = submitted.Item.ID
				for sql, dst := range map[string]*string{
					"SELECT entity_id FROM memory_entities WHERE memory_id=? LIMIT 1":          &entity,
					"SELECT json_extract(canonical_refs_json,'$[0]') FROM memories WHERE id=?": &canonical,
				} {
					if err := site.db.QueryRow(t.Context(), sql, id).Scan(dst); err != nil || *dst == "" {
						t.Fatal(sql, *dst, err)
					}
				}
			}
			url := "/api/memory/items/" + id
			if !enabled {
				i95HTTP(t, site, "GET", url, nil, 404)
			} else if !strings.Contains(string(i95HTTP(t, site, "GET", url, nil, 200)), text) {
				t.Fatal("native detail missing")
			}
			var count int
			if err := site.db.QueryRow(t.Context(), "SELECT COUNT(*) FROM memories WHERE id=? AND content=?", id, text).Scan(&count); err != nil || count != 1 {
				t.Fatal(count, err)
			}
			type availability struct {
				Name      string
				Available bool
				Reason    string
			}
			list := i95Decode[struct{ Actions []availability }](t, i95HTTP(t, site, "GET", "/api/actions", nil, 200))
			index := map[string]availability{}
			for _, action := range list.Actions {
				index[action.Name] = action
			}
			for _, tc := range []struct {
				name   string
				args   map[string]any
				legacy bool
			}{
				{"memory.search", map[string]any{"q": "Release board"}, true},
				{"memory.get", map[string]any{"id": id}, false},
				{"memory.entity.get", map[string]any{"id": entity}, false},
				{"memory.timeline", map[string]any{"id": entity}, false},
				{"memory.canonical", map[string]any{"id": canonical}, false},
				{"memory.agent-memory", map[string]any{"id": "reviewer"}, false},
				{"memory.list", map[string]any{"scope": "global", "status": "active", "limit": 5}, false},
				{"memory.entities", nil, true}, {"memory.agents", nil, true},
				{"memory.traverse", nil, true}, {"memory.conflicts", nil, true},
				{"memory.graph", map[string]any{"entityId": entity}, true},
				{"memory.pyramid", map[string]any{"entityId": entity}, true},
			} {
				endpoint := "/api/actions/" + tc.name
				desc := i95Decode[struct{ Action availability }](t, i95HTTP(t, site, "GET", endpoint, nil, 200)).Action
				if desc.Name != tc.name || desc != index[tc.name] || desc.Available != enabled || !enabled && !strings.Contains(desc.Reason, "记忆模块未启用") || enabled && desc.Reason != "" {
					t.Fatal(tc.name, desc, index[tc.name])
				}
				if enabled && tc.name == "memory.search" {
					continue // Reading search results also updates recall statistics.
				}
				status := 200
				if !enabled && !tc.legacy {
					status = 404
				}
				if tc.args == nil {
					tc.args = map[string]any{}
				}
				raw := i95HTTP(t, site, "POST", endpoint, tc.args, status)
				result := i95Decode[struct {
					Data  any
					Error struct{ Code string }
				}](t, raw)
				if !enabled {
					t.Logf("%s available=%v reason=%q status=%d", tc.name, desc.Available, desc.Reason, status)
					if strings.Contains(string(raw), text) || strings.Contains(string(raw), id) {
						t.Fatal("disabled module exposed stored content", tc.name)
					}
					if status == 404 {
						if result.Error.Code != "NOT_FOUND" || result.Data != nil {
							t.Fatal(tc.name, string(raw))
						}
					} else {
						var empty any = []any{}
						if tc.name == "memory.search" {
							empty = map[string]any{"items": nil, "query": "", "maxChars": float64(0)}
						}
						if tc.name == "memory.graph" {
							empty = map[string]any{"nodes": []any{}, "edges": []any{}}
						}
						if tc.name == "memory.pyramid" {
							empty = map[string]any{"nodes": []any{}}
						}
						if !reflect.DeepEqual(result.Data, empty) {
							t.Fatal(tc.name, string(raw))
						}
					}
					continue
				}
				if !desc.Available || result.Data == nil {
					t.Fatal(tc.name, desc, string(raw))
				}
				if step == "enabled" {
					snapshots[tc.name] = result.Data
				} else if !reflect.DeepEqual(result.Data, snapshots[tc.name]) {
					previous, _ := json.Marshal(snapshots[tc.name])
					t.Fatalf("%s changed after restart: %s => %s", tc.name, previous, raw)
				}
			}
		}) {
			return
		}
	}
}
