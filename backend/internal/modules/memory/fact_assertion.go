package memory

import (
	"context"
	"database/sql"
	"slices"
	"strings"

	corememory "simo/internal/core/memory"
)

func candidateType(c corememory.Candidate) string {
	if typ := strings.TrimSpace(c.Type); typ != "" {
		return typ
	}
	switch c.Kind {
	case "experience":
		return "procedural"
	case "progress":
		return "working"
	case "preference", "decision":
		return "norm"
	default:
		return "semantic"
	}
}

func candidateAssertion(c corememory.Candidate) string {
	return firstNonEmpty(strings.TrimSpace(c.Assertion), "fact")
}

func candidateOwner(c corememory.Candidate) string {
	return "agent:" + firstNonEmpty(strings.TrimPrefix(strings.TrimSpace(c.OwnerAgent), "agent:"), "simo")
}

func candidateSensitivity(c corememory.Candidate) string {
	return firstNonEmpty(strings.TrimSpace(c.Sensitivity), "normal")
}

func candidateCanonicalRefs(c corememory.Candidate, text string) []string {
	if len(c.CanonicalRefs) != 0 {
		return c.CanonicalRefs
	}
	return []string{canonicalIDFor(text, c.Refs)}
}

func factSubject(c corememory.Candidate, scope string) string {
	for _, entity := range c.EntityRefs {
		if id := strings.TrimSpace(entity); id != "" {
			return id
		}
	}
	if scope != "" {
		return entityIDForScope(scope)
	}
	return "ent-agent-simo"
}

// A fact merge is confined to its primary subject and exact write boundary.
// The candidate's source session is provenance, not permission to write another slot.
func (m *Module) submitFactAssertionTx(ctx context.Context, tx *sql.Tx, c corememory.Candidate, result *corememory.SubmitResult, now int64) error {
	c.FactKey = strings.TrimSpace(c.FactKey)
	c.OwnerAgent = candidateOwner(c)
	c.Sensitivity = candidateSensitivity(c)
	subject := factSubject(c, c.Scope)
	key := hashMemoryText(mustJSON([]any{c.FactKey, subject, c.Scope, c.OwnerAgent, c.Sensitivity,
		normalizeText(c.Content), c.Source, c.Refs, c.CanonicalRefs}))
	var itemID string
	err := tx.QueryRowContext(ctx, `SELECT item_id,status,conflict_id FROM memory_candidates WHERE candidate_key=?`, key).
		Scan(&itemID, &result.Outcome, &result.ConflictID)
	if err == nil {
		result.Item, err = scanItemRow(tx.QueryRowContext(ctx, itemSelect+` WHERE id = ?`, itemID))
		return err
	}
	if err != sql.ErrNoRows {
		return err
	}

	var canonical, raw, previousKey string
	err = tx.QueryRowContext(ctx, `SELECT m.id,m.canonical_refs_json,m.raw_refs_json,m.fact_key FROM memories m
		LEFT JOIN memory_items i ON i.id=m.id
		WHERE m.type='semantic' AND m.assertion='fact' AND m.status='active' AND m.legacy_scope=? AND m.owner_agent=? AND m.sensitivity=?
		AND ((m.fact_key=? AND m.fact_subject=?) OR
			(?<>'' AND i.key=? AND i.kind=? AND (m.fact_key='' OR m.fact_key LIKE 'legacy|%') AND
			 (m.fact_subject=? OR (m.fact_subject='' AND EXISTS(SELECT 1 FROM memory_entities e WHERE e.memory_id=m.id AND e.entity_id=? AND e.role='primary')))))
		ORDER BY m.fact_key=? DESC,m.updated_at DESC,m.id LIMIT 1`,
		c.Scope, c.OwnerAgent, c.Sensitivity, c.FactKey, subject, c.Key, c.Key, c.Kind, subject, subject, c.FactKey).
		Scan(&itemID, &canonical, &raw, &previousKey)
	if err != nil && err != sql.ErrNoRows {
		return err
	}

	result.Item = newItem(c, now)
	result.Outcome = "accepted"
	var previousCanonical []string
	var mergeSources, newConflict bool
	if err == nil {
		existing, err := loadFactLegacyItem(ctx, tx, itemID, c)
		if err != nil {
			return err
		}
		if previousKey != c.FactKey {
			if err := adoptLegacyFactSlot(ctx, tx, c, existing, subject, previousKey, now); err != nil {
				return err
			}
		}
		if normalizeText(existing.Content) == normalizeText(c.Content) {
			result.Item = existing
			result.Outcome = "merged"
			mergeSources = true
		} else {
			result.Outcome = "disputed"
			var alternative string
			err := tx.QueryRowContext(ctx, `SELECT m.id,m.canonical_refs_json,m.raw_refs_json,p.id FROM memories m
				JOIN memory_conflicts p ON p.item_b=m.id AND p.item_a=? JOIN conflicts v ON v.id=p.id AND v.status='open'
				WHERE m.type='semantic' AND m.assertion='fact' AND m.status='disputed' AND m.content=?
				AND m.fact_key=? AND m.fact_subject=? AND m.legacy_scope=? AND m.owner_agent=? AND m.sensitivity=?
				ORDER BY m.created_at,m.id LIMIT 1`, itemID, c.Content, c.FactKey, subject, c.Scope, c.OwnerAgent, c.Sensitivity).
				Scan(&alternative, &canonical, &raw, &result.ConflictID)
			switch err {
			case nil:
				result.Item, err = loadFactLegacyItem(ctx, tx, alternative, c)
				if err != nil {
					return err
				}
				mergeSources = true
			case sql.ErrNoRows:
				result.Item.Status = corememory.StatusDisputed
				result.Item.ConflictWith = []string{existing.ID}
				result.ConflictID = newID("conf")
				newConflict = true
			default:
				return err
			}
		}
	}
	if mergeSources {
		previousCanonical = append([]string{}, decodeStringArray(canonical)...)
		oldRefs := appendUniqueStrings(slices.Clone(result.Item.Refs), decodeStringArray(raw)...)
		newRefs := appendUniqueStrings(slices.Clone(oldRefs), c.Refs...)
		newCanonical := appendUniqueStrings(slices.Clone(previousCanonical), candidateCanonicalRefs(c, c.Content)...)
		if !slices.Equal(oldRefs, newRefs) || !slices.Equal(previousCanonical, newCanonical) {
			result.Item.Strength++
		}
		result.Item.Refs = newRefs
		result.Item.Confidence = max(result.Item.Confidence, c.Confidence)
		result.Item.Importance = max(result.Item.Importance, c.Importance)
		result.Item.UpdatedAt = now
		err = updateItemTx(ctx, tx, result.Item)
	} else {
		err = insertItemTx(ctx, tx, result.Item)
	}
	if err != nil {
		return err
	}
	if err := m.syncV3WithSourcesTx(ctx, tx, c, result.Item, now, previousCanonical); err != nil {
		return err
	}
	if newConflict {
		const reason = "同 factKey 不同值"
		if _, err := tx.ExecContext(ctx, `INSERT INTO memory_conflicts(id,item_a,item_b,reason,created_at) VALUES (?,?,?,?,?)`,
			result.ConflictID, itemID, result.Item.ID, reason, now); err != nil {
			return err
		}
		if err := writeV3FactConflict(ctx, tx, result.ConflictID, itemID, result.Item.ID, reason, now); err != nil {
			return err
		}
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO memory_candidates(id,op,kind,scope,content,source,authority,confidence,refs,status,item_id,conflict_id,created_at,
		candidate_key,type,sub_type,owner_agent,assertion,fact_key,canonical_refs_json,entity_refs_json)
		VALUES (?,'add',?,?,?,?,?,?,?,?,?,?,?,?, 'semantic',?,?,'fact',?,?,?)`,
		newID("cand"), c.Kind, c.Scope, c.Content, c.Source, c.Authority, c.Confidence, mustJSON(c.Refs), result.Outcome, result.Item.ID,
		result.ConflictID, now, key, c.SubType, c.OwnerAgent, c.FactKey, mustJSON(candidateCanonicalRefs(c, c.Content)), mustJSON(c.EntityRefs))
	return err
}

func adoptLegacyFactSlot(ctx context.Context, tx *sql.Tx, c corememory.Candidate, existing corememory.Item, subject, oldKey string, now int64) error {
	if _, err := tx.ExecContext(ctx, `UPDATE memories SET fact_key=?,fact_subject=? WHERE id=?`, c.FactKey, subject, existing.ID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO entity_facts(fact_key,subject_entity,predicate,active_memory_id,active_since,updated_at,legacy_scope,owner_agent,sensitivity)
		SELECT ?,?,'legacy',id,valid_from,?,?,?,? FROM memories WHERE id=?
		ON CONFLICT(fact_key,subject_entity,legacy_scope,owner_agent,sensitivity) DO UPDATE SET
			active_memory_id=excluded.active_memory_id,active_since=excluded.active_since,updated_at=excluded.updated_at`,
		c.FactKey, subject, now, c.Scope, c.OwnerAgent, c.Sensitivity, existing.ID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM entity_facts WHERE fact_key=? AND active_memory_id=? AND disputed_memory_ids_json='[]'`, oldKey, existing.ID); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `UPDATE entity_facts SET active_memory_id='',updated_at=? WHERE fact_key=? AND active_memory_id=?`, now, oldKey, existing.ID)
	return err
}

func loadFactLegacyItem(ctx context.Context, tx *sql.Tx, id string, c corememory.Candidate) (corememory.Item, error) {
	item, err := scanItemRow(tx.QueryRowContext(ctx, itemSelect+` WHERE id = ? AND scope = ?`, id, c.Scope))
	if err != sql.ErrNoRows {
		return item, err
	}
	// A V3-only fact can acquire a legacy projection without replacing its ID or provenance.
	item, err = scanItemRow(tx.QueryRowContext(ctx, `SELECT id,COALESCE(NULLIF(legacy_kind,''),'fact'),legacy_scope,?,content,source,authority,confidence,
		status,version,importance,strength,raw_refs_json,conflict_with_json,created_at,updated_at FROM memories WHERE id=?`, c.Key, id))
	if err != nil {
		return item, err
	}
	return item, insertItemTx(ctx, tx, item)
}

func writeV3FactConflict(ctx context.Context, tx *sql.Tx, id, first, second, reason string, now int64) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO conflicts(id,type,memory_a,memory_b,status,reason,created_at,updated_at)
		VALUES (?, 'fact_contradiction', ?, ?, 'open', ?, ?, ?)`, id, first, second, reason, now, now)
	return err
}
