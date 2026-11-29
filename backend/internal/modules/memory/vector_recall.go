package memory

import (
	"context"
	"database/sql"
	"encoding/json"
	"math"
	"sort"
	"strings"
	"time"
)

// 本地字符 n-gram TF-IDF 向量；无第三方依赖，索引可整块重建。
type localVectorDoc struct {
	kind   string
	refID  string
	tokens []string
}

type vectorRecallStats struct {
	Documents int `json:"documents"`
	Terms     int `json:"terms"`
}

func buildRecallVectorDocs(ctx context.Context, tx *sql.Tx) ([]localVectorDoc, error) {
	rows, err := tx.QueryContext(ctx, `SELECT id,content FROM memories WHERE status IN ('active','disputed') AND content<>'' ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var docs []localVectorDoc
	for rows.Next() {
		var id, content string
		if err := rows.Scan(&id, &content); err != nil {
			return nil, err
		}
		docs = append(docs, localVectorDoc{kind: "memory", refID: id, tokens: recallNGrams(content)})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	entities, err := tx.QueryContext(ctx, `SELECT id,name,canonical_name,aliases_json FROM entities WHERE status='active' AND entity_class='semantic' ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer entities.Close()
	for entities.Next() {
		var id, name, canonical, aliases string
		if err := entities.Scan(&id, &name, &canonical, &aliases); err != nil {
			return nil, err
		}
		text := strings.Join(append([]string{name, canonical}, decodeStringArray(aliases)...), " ")
		docs = append(docs, localVectorDoc{kind: "entity", refID: id, tokens: recallNGrams(text)})
	}
	return docs, entities.Err()
}

func (m *Module) rebuildRecallVectors(ctx context.Context) (vectorRecallStats, error) {
	var stats vectorRecallStats
	err := m.store.Write(ctx, func(tx *sql.Tx) error {
		var err error
		stats, err = rebuildRecallVectorsTx(ctx, tx)
		return err
	})
	return stats, err
}

func rebuildRecallVectorsTx(ctx context.Context, tx *sql.Tx) (vectorRecallStats, error) {
	docs, err := buildRecallVectorDocs(ctx, tx)
	if err != nil {
		return vectorRecallStats{}, err
	}
	df := map[string]int{}
	totalDocs := 0
	for _, doc := range docs {
		if len(doc.tokens) == 0 {
			continue
		}
		totalDocs++
		seen := map[string]bool{}
		for _, term := range doc.tokens {
			if !seen[term] {
				seen[term] = true
				df[term]++
			}
		}
	}
	now := time.Now().UnixMilli()
	if _, err := tx.ExecContext(ctx, `DELETE FROM recall_vectors`); err != nil {
		return vectorRecallStats{}, err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM recall_vector_terms`); err != nil {
		return vectorRecallStats{}, err
	}
	for term, frequency := range df {
		if _, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO recall_vector_terms(term,df,updated_at)
				VALUES (?,?,?)`, term, frequency, now); err != nil {
			return vectorRecallStats{}, err
		}
	}
	for _, doc := range docs {
		vector, norm := tfidfWeights(doc.tokens, df, totalDocs)
		if norm == 0 {
			continue
		}
		encoded, _ := json.Marshal(vector)
		if _, err := tx.ExecContext(ctx, `INSERT INTO recall_vectors(kind,ref_id,vector_json,norm,updated_at)
				VALUES (?,?,?,?,?)`, doc.kind, doc.refID, string(encoded), norm, now); err != nil {
			return vectorRecallStats{}, err
		}
	}
	return vectorRecallStats{Documents: totalDocs, Terms: len(df)}, nil
}

// Both documents and queries use the same smoothed inverse-document frequency.
func tfidfWeights(tokens []string, frequencies map[string]int, documents int) (map[string]float64, float64) {
	counts := map[string]int{}
	for _, term := range tokens {
		counts[term]++
	}
	vec := make(map[string]float64, len(counts))
	var squaredNorm float64
	for term, n := range counts {
		idf := math.Log(float64(documents+1)/float64(frequencies[term]+1)) + 1
		weight := float64(n) / float64(len(tokens)) * idf
		vec[term] = weight
		squaredNorm += weight * weight
	}
	return vec, math.Sqrt(squaredNorm)
}

func recallNGrams(text string) []string {
	normalized := normalizeRecallText(text)
	runes := []rune(normalized)
	if len(runes) == 0 {
		return nil
	}
	out := make([]string, 0, len(runes)*2)
	for n := 2; n <= 3; n++ {
		for i := 0; i+n <= len(runes); i++ {
			term := string(runes[i : i+n])
			if strings.TrimSpace(term) == "" {
				continue
			}
			out = append(out, string(rune('0'+n))+":"+term)
		}
	}
	return out
}

func (m *Module) localVectorSearch(ctx context.Context, query string, topK int) ([]VectorHit, error) {
	if topK <= 0 {
		topK = 20
	}
	tokens := recallNGrams(query)
	terms := map[string]int{}
	rows, err := m.store.Query(ctx, `SELECT term,df FROM recall_vector_terms WHERE term IN(SELECT value FROM json_each(?))`, mustJSON(tokens))
	if err != nil {
		return nil, ErrVectorUnavailable
	}
	for rows.Next() {
		var term string
		var df int
		if err := rows.Scan(&term, &df); err != nil {
			rows.Close()
			return nil, ErrVectorUnavailable
		}
		terms[term] = df
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, ErrVectorUnavailable
	}
	if err := rows.Close(); err != nil {
		return nil, ErrVectorUnavailable
	}
	var docCount int
	if err := m.store.QueryRow(ctx, `SELECT COUNT(*) FROM recall_vectors`).Scan(&docCount); err != nil || docCount == 0 {
		return nil, ErrVectorUnavailable
	}
	if len(terms) == 0 {
		return []VectorHit{}, nil
	}
	queryVector, queryNorm := tfidfWeights(tokens, terms, docCount)
	vectorRows, err := m.store.Query(ctx, `SELECT kind,ref_id,vector_json,norm FROM recall_vectors`)
	if err != nil {
		return nil, ErrVectorUnavailable
	}
	hits := make([]VectorHit, 0, topK*2)
	for vectorRows.Next() {
		var kind, refID, vectorJSON string
		var norm float64
		if err := vectorRows.Scan(&kind, &refID, &vectorJSON, &norm); err != nil {
			vectorRows.Close()
			return nil, ErrVectorUnavailable
		}
		var vector map[string]float64
		if json.Unmarshal([]byte(vectorJSON), &vector) != nil || norm <= 0 {
			vectorRows.Close()
			return nil, ErrVectorUnavailable
		}
		dot := 0.0
		for term, weight := range queryVector {
			if value, ok := vector[term]; ok {
				dot += weight * value
			}
		}
		if dot <= 0 {
			continue
		}
		score := dot / (queryNorm * norm)
		hit := VectorHit{Score: score}
		if kind == "memory" {
			hit.ItemID = refID
		} else {
			hit.EntityID = refID
		}
		hits = append(hits, hit)
	}
	if err := vectorRows.Err(); err != nil {
		vectorRows.Close()
		return nil, ErrVectorUnavailable
	}
	if err := vectorRows.Close(); err != nil {
		return nil, ErrVectorUnavailable
	}
	sort.Slice(hits, func(i, j int) bool {
		if hits[i].Score != hits[j].Score {
			return hits[i].Score > hits[j].Score
		}
		return firstNonEmpty(hits[i].ItemID, hits[i].EntityID) < firstNonEmpty(hits[j].ItemID, hits[j].EntityID)
	})
	if len(hits) > topK {
		hits = hits[:topK]
	}
	return hits, nil
}
