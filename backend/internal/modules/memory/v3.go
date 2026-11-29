package memory

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"strings"

	corememory "simo/internal/core/memory"
)

func canonicalIDFor(text string, refs []string) string {
	raw, _ := json.Marshal(refs)
	material := strings.Join(refs, "|") + "|v0.3|" + text + "|" + string(raw)
	sum := sha256.Sum256([]byte(material))
	return "can-" + hex.EncodeToString(sum[:12])
}

func contentHash(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:16])
}

// syncV3Tx 双写 v0.3 主表；与旧 memory_items 同一事务。
func (m *Module) syncV3Tx(ctx context.Context, tx *sql.Tx, c corememory.Candidate, item corememory.Item, now int64) error {
	return m.syncV3WithSourcesTx(ctx, tx, c, item, now, nil)
}

func (m *Module) syncV3WithSourcesTx(ctx context.Context, tx *sql.Tx, c corememory.Candidate, item corememory.Item, now int64, previousCanonical []string) error {
	itemType := candidateType(c)
	subType := c.Kind
	isPreference := itemType == "norm" && strings.TrimSpace(c.SubType) == corememory.KindPreference
	if isPreference {
		subType = corememory.KindPreference
	}
	owner := firstNonEmpty(strings.TrimSpace(c.OwnerAgent), "agent:simo")
	assertion := candidateAssertion(c)
	factKey := strings.TrimSpace(c.FactKey)
	if factKey == "" && itemType == "semantic" && assertion == "fact" {
		factKey = "legacy|" + contentHash(item.Content)
	}
	subject := ""
	if itemType == "semantic" && assertion == "fact" && factKey != "" {
		subject = factSubject(c, item.Scope)
		owner = candidateOwner(c)
	}
	sourceText := item.Content
	if previousCanonical != nil {
		sourceText = c.Content
	}
	refs := candidateCanonicalRefs(c, sourceText)
	canonicalID := refs[0]
	if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO canonical_units(
		id, canonical_key, canonical_text, raw_refs_json, frame_json, intent, status, canonicalizer_version, created_at)
		VALUES (?, ?, ?, ?, '{}', 'assert', 'ok', 'v0.3', ?)`,
		canonicalID, canonicalID, sourceText, mustJSON(c.Refs), now); err != nil {
		return err
	}
	status := item.Status
	if status == "" {
		status = corememory.StatusActive
	}
	sensitivity := candidateSensitivity(c)
	if isPreference && item.Version > 1 {
		// A pre-fix consolidation may have promoted this preference to an automatic fact.
		// Retire that active pointer and retain the original slot and dispute history.
		if _, err := tx.ExecContext(ctx, `UPDATE entity_facts AS f SET active_memory_id='',updated_at=?
			WHERE f.predicate='legacy' AND f.qualifier_json='{}' AND EXISTS (
				SELECT 1 FROM memories m WHERE m.id=? AND m.type='semantic' AND m.sub_type='fact' AND m.assertion='fact'
				AND m.fact_key=? AND m.fact_subject=? AND m.legacy_scope=? AND m.owner_agent=? AND m.sensitivity=?
				AND (f.active_memory_id,f.fact_key,f.subject_entity,f.legacy_scope,f.owner_agent,f.sensitivity) =
					(m.id,m.fact_key,m.fact_subject,m.legacy_scope,m.owner_agent,m.sensitivity))`,
			now, item.ID, "legacy|"+contentHash(item.Content), factSubject(c, item.Scope), item.Scope, candidateOwner(c), sensitivity); err != nil {
			return err
		}
	}
	rawRefs := mustJSON(c.Refs)
	if previousCanonical != nil {
		rawRefs = mustJSON(item.Refs)
		refs = appendUniqueStrings(previousCanonical, refs...)
	}
	canonicalRefs := mustJSON(refs)
	conflicts := mustJSON(item.ConflictWith)
	layer := item.Layer
	if layer == 0 {
		switch itemType {
		case "scene":
			layer = 0
		case "semantic", "norm":
			layer = 1
		case "procedural":
			layer = 2
		case "working":
			layer = 0
		}
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO memories(
		id,type,sub_type,owner_agent,assertion,attributed_to,fact_key,content,canonical_refs_json,
		raw_refs_json,source,authority,confidence,status,version,layer,importance,strength,last_used_at,
		valid_from,valid_until,sensitivity,canonicalizer_version,content_hash,canonical_missing,
		legacy_kind,legacy_scope,conflict_with_json,created_at,updated_at,fact_subject)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(id) DO UPDATE SET
			type=excluded.type, sub_type=excluded.sub_type, owner_agent=excluded.owner_agent,
			assertion=excluded.assertion, attributed_to=excluded.attributed_to, fact_key=excluded.fact_key,
			content=excluded.content, canonical_refs_json=excluded.canonical_refs_json,
			raw_refs_json=excluded.raw_refs_json, source=excluded.source, authority=excluded.authority,
			confidence=excluded.confidence, status=excluded.status, version=excluded.version,
			layer=excluded.layer, importance=excluded.importance, strength=excluded.strength,
			valid_from=excluded.valid_from, valid_until=excluded.valid_until,
			sensitivity=excluded.sensitivity, canonicalizer_version=excluded.canonicalizer_version,
			content_hash=excluded.content_hash, canonical_missing=0,
			legacy_kind=excluded.legacy_kind, legacy_scope=excluded.legacy_scope,
			conflict_with_json=excluded.conflict_with_json, updated_at=excluded.updated_at,fact_subject=excluded.fact_subject`,
		item.ID, itemType, subType, owner, assertion, strings.TrimSpace(c.AttributedTo), factKey,
		item.Content, canonicalRefs, rawRefs, item.Source, item.Authority, item.Confidence, status,
		item.Version, layer, item.Importance, item.Strength, item.UpdatedAt, item.CreatedAt, 0,
		sensitivity, "v0.3", contentHash(item.Content), 0, item.Kind, item.Scope, conflicts,
		item.CreatedAt, item.UpdatedAt, subject); err != nil {
		return err
	}
	if assertion == "opinion" && c.AttributedTo != "" {
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO attribution(
			id, memory_id, attributed_to, stance, confidence, source, created_at)
			VALUES (?, ?, ?, 'assert', ?, 'canonical', ?)`,
			newID("attr"), item.ID, c.AttributedTo, item.Confidence, now); err != nil {
			return err
		}
	}
	if err := syncScopeOwnership(ctx, tx, item, c.OwnerAgent, now); err != nil {
		return err
	}
	entityIDs := c.EntityRefs
	if len(entityIDs) == 0 && item.Scope != "" {
		entityIDs = []string{entityIDForScope(item.Scope)}
	}
	if len(entityIDs) == 0 {
		entityIDs = []string{"ent-agent-simo"}
	}
	for _, entityID := range entityIDs {
		if entityID == "" {
			continue
		}
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO entities(
			id,kind,name,canonical_name,owner_agent,created_at,updated_at)
			VALUES (?, 'domain', ?, ?, ?, ?, ?)`, entityID, entityID, entityID, owner, now, now); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO memory_entities(memory_id,entity_id,role,source)
			VALUES (?, ?, 'primary', 'canonical')`, item.ID, entityID); err != nil {
			return err
		}
	}
	if subject != "" {
		disputed := "[]"
		if status == corememory.StatusDisputed {
			disputed = mustJSON([]string{item.ID})
		}
		active := item.ID
		if status != corememory.StatusActive {
			active = ""
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO entity_facts(fact_key,subject_entity,predicate,qualifier_json,
			active_memory_id,active_since,disputed_memory_ids_json,updated_at,legacy_scope,owner_agent,sensitivity)
			VALUES (?, ?, 'legacy', '{}', ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(fact_key,subject_entity,legacy_scope,owner_agent,sensitivity) DO UPDATE SET
				active_memory_id=CASE WHEN excluded.active_memory_id<>'' THEN excluded.active_memory_id ELSE entity_facts.active_memory_id END,
				active_since=CASE WHEN excluded.active_memory_id<>'' AND excluded.active_memory_id<>entity_facts.active_memory_id
					THEN excluded.active_since ELSE entity_facts.active_since END,
				disputed_memory_ids_json=CASE WHEN excluded.disputed_memory_ids_json='[]' OR EXISTS(
					SELECT 1 FROM json_each(entity_facts.disputed_memory_ids_json) WHERE value=json_extract(excluded.disputed_memory_ids_json,'$[0]'))
					THEN entity_facts.disputed_memory_ids_json ELSE json_insert(entity_facts.disputed_memory_ids_json,'$[#]',json_extract(excluded.disputed_memory_ids_json,'$[0]')) END,
				updated_at=excluded.updated_at`,
			factKey, subject, active, now, disputed, now, item.Scope, owner, sensitivity); err != nil {
			return err
		}
	}
	if len(entityIDs) > 0 && item.Content != "" {
		for _, view := range []string{"what_happened", "what_is", "what_should", "how_to", "current_state"} {
			nodeID := "pyr-" + item.ID + "-" + view
			if _, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO pyramid_nodes(
				id, entity_id, level, view, text, coverage, status, config_version, created_at, invalid_at)
				VALUES (?, ?, 0, ?, ?, 1.0, 'active', 'v1', ?, 0)`,
				nodeID, entityIDs[0], view, item.Content, now); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO pyramid_sources(node_id, source_kind, source_id, source_version)
				VALUES (?, 'memory', ?, ?) ON CONFLICT(node_id,source_kind,source_id) DO UPDATE SET source_version=excluded.source_version`, nodeID, item.ID, item.Version); err != nil {
				return err
			}
		}
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM memory_fts_v3 WHERE memory_id = ?`, item.ID); err != nil {
		return err
	}
	if status != corememory.StatusRetracted {
		if _, err := tx.ExecContext(ctx, `INSERT INTO memory_fts_v3(memory_id,content) VALUES (?,?)`, item.ID, item.Content); err != nil {
			return err
		}
	}
	return refreshMemoryPyramid(ctx, tx, item.ID, now)
}

// A session or task with an explicit agent supplies an observed ownership relation.
// Other scopes have no owner relation. Keep the source memory and version for graph recall.
func syncScopeOwnership(ctx context.Context, tx *sql.Tx, item corememory.Item, owner string, now int64) error {
	owner = strings.TrimSpace(owner)
	if owner == "" {
		return nil
	}
	agentName := strings.TrimPrefix(owner, "agent:")
	if agentName == "" {
		return nil
	}
	owner = "agent:" + agentName
	var kind, name string
	switch {
	case strings.HasPrefix(item.Scope, "domain:session-"):
		kind, name = "conversation", strings.TrimPrefix(item.Scope, "domain:session-")
	case strings.HasPrefix(item.Scope, "task:"):
		kind, name = "task", strings.TrimPrefix(item.Scope, "task:")
	default:
		return nil
	}
	if name == "" {
		return nil
	}
	scopeID, agentID := entityIDForScope(item.Scope), entityIDForScope(owner)
	if _, err := tx.ExecContext(ctx, `INSERT INTO entities(id,kind,name,canonical_name,owner_agent,created_at,updated_at)
		VALUES (?,?,?,?,?,?,?) ON CONFLICT(id) DO UPDATE SET kind=excluded.kind,owner_agent=excluded.owner_agent,updated_at=excluded.updated_at,
		name=CASE WHEN entities.name IN(entities.id,?) THEN excluded.name ELSE entities.name END,
		canonical_name=CASE WHEN entities.canonical_name IN(entities.id,?) THEN excluded.canonical_name ELSE entities.canonical_name END`,
		scopeID, kind, name, name, owner, now, now, item.Scope, item.Scope); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO entities(id,kind,name,canonical_name,owner_agent,created_at,updated_at)
		VALUES (?,'agent',?,?,?,?,?)`, agentID, agentName, agentName, owner, now, now); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE entity_relations SET valid_to=? WHERE from_entity=? AND rel_type='owned_by'
		AND source='memory_scope' AND to_entity<>? AND valid_to=0`, now, scopeID, agentID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE recall_edges SET valid_to=? WHERE valid_to=0 AND edge_id IN
		(SELECT id FROM entity_relations WHERE from_entity=? AND rel_type='owned_by' AND source='memory_scope' AND valid_to=?)`, now, scopeID, now); err != nil {
		return err
	}
	relationID := "owner-" + contentHash(scopeID+"\x00"+agentID)
	attrs := mustJSON(map[string]any{"sourceItem": item.ID, "sourceVersion": item.Version})
	if _, err := tx.ExecContext(ctx, `INSERT INTO entity_relations(id,from_entity,to_entity,rel_type,attrs_json,source,confidence,valid_from,valid_to,created_at)
		VALUES (?,?,?,'owned_by',?,'memory_scope',1,?,0,?) ON CONFLICT(id) DO UPDATE SET
		attrs_json=excluded.attrs_json,valid_from=CASE WHEN entity_relations.valid_to>0 THEN excluded.valid_from ELSE entity_relations.valid_from END,valid_to=0`,
		relationID, scopeID, agentID, attrs, now, now); err != nil {
		return err
	}
	for _, direction := range []string{"forward", "reverse"} {
		src, dst := scopeID, agentID
		if direction == "reverse" {
			src, dst = dst, src
		}
		if _, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO recall_edges(edge_id,direction,src_entity,rel_type,dst_entity,source_item,source_version,confidence,valid_from,valid_to)
			SELECT id,?,?,'owned_by',?,?,?,confidence,valid_from,valid_to FROM entity_relations WHERE id=?`,
			direction, src, dst, item.ID, item.Version, relationID); err != nil {
			return err
		}
	}
	return nil
}

// A status change retains the original source, owner, canonical references and attribution.
func syncMemoryStateTx(ctx context.Context, tx *sql.Tx, item corememory.Item) error {
	if _, err := tx.ExecContext(ctx, `UPDATE memories SET status=?,version=?,updated_at=?,conflict_with_json=? WHERE id=?`, item.Status, item.Version, item.UpdatedAt, mustJSON(item.ConflictWith), item.ID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE entity_facts SET active_memory_id='',updated_at=? WHERE active_memory_id=?`, item.UpdatedAt, item.ID); err != nil {
		return err
	}
	if item.Status == corememory.StatusRetracted {
		if _, err := tx.ExecContext(ctx, `DELETE FROM memory_fts_v3 WHERE memory_id=?`, item.ID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE pyramid_nodes SET status='stale',invalid_at=? WHERE level=0 AND id IN (SELECT node_id FROM pyramid_sources WHERE source_kind='memory' AND source_id=?)`, item.UpdatedAt, item.ID); err != nil {
			return err
		}
	}
	return refreshMemoryPyramid(ctx, tx, item.ID, item.UpdatedAt)
}

func entityIDForScope(scope string) string {
	return "ent-" + strings.ReplaceAll(scope, ":", "-")
}

func firstEntity(ids []string) string {
	if len(ids) > 0 {
		return ids[0]
	}
	return ""
}

func mustJSON(value any) string {
	raw, _ := json.Marshal(value)
	return string(raw)
}
func (m *Module) enrichV3(ctx context.Context, items []corememory.Item) {
	if !m.v3Read {
		return
	}
	for i := range items {
		var itemType, subType, owner, assertion, attributedTo, factKey, canonicalRefs, contentHashValue string
		var layer, validFrom, validUntil int64
		err := m.store.QueryRow(ctx, `SELECT type,sub_type,owner_agent,assertion,attributed_to,fact_key,
			canonical_refs_json,layer,valid_from,valid_until,content_hash FROM memories WHERE id=?`, items[i].ID).
			Scan(&itemType, &subType, &owner, &assertion, &attributedTo, &factKey,
				&canonicalRefs, &layer, &validFrom, &validUntil, &contentHashValue)
		if err != nil {
			continue
		}
		items[i].Type = itemType
		items[i].SubType = subType
		items[i].OwnerAgent = owner
		items[i].Assertion = assertion
		items[i].AttributedTo = attributedTo
		items[i].FactKey = factKey
		items[i].Layer = int(layer)
		items[i].ValidFrom = validFrom
		items[i].ValidUntil = validUntil
		_ = json.Unmarshal([]byte(canonicalRefs), &items[i].CanonicalRefs)
		var entityIDs []string
		if rows, err := m.store.Query(ctx, `SELECT entity_id FROM memory_entities WHERE memory_id=?`, items[i].ID); err == nil {
			for rows.Next() {
				var id string
				if rows.Scan(&id) == nil {
					entityIDs = append(entityIDs, id)
				}
			}
			_ = rows.Close()
		}
		items[i].EntityRefs = entityIDs
		if rows, err := m.store.Query(ctx, `SELECT attributed_to,stance,confidence,source FROM attribution WHERE memory_id=?`, items[i].ID); err == nil {
			for rows.Next() {
				var attribution corememory.Attribution
				if rows.Scan(&attribution.AttributedTo, &attribution.Stance, &attribution.Confidence, &attribution.Source) == nil {
					items[i].Attribution = append(items[i].Attribution, attribution)
				}
			}
			_ = rows.Close()
		}
	}
}
