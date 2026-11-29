package memory

import (
	"context"
	"sort"
	"strings"
	"unicode"
)

// A literal phrase wins. Separate words and Chinese trigrams also find its
// sources when an ordinary conversational question surrounds the relevant text.
func recallMatchExpression(normalized string) string {
	phrase := queryMatch(normalized)
	if phrase == "" {
		return ""
	}
	terms := []string{phrase}
	seen := map[string]bool{phrase: true}
	add := func(raw string) {
		term := queryMatch(raw)
		if term != "" && !seen[term] && len(terms) < 32 {
			terms = append(terms, term)
			seen[term] = true
		}
	}
	for _, word := range strings.FieldsFunc(normalized, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsNumber(r) }) {
		add(word)
		runes := []rune(word)
		for i := 0; i+3 <= len(runes) && len(terms) < 32; i++ {
			if unicode.Is(unicode.Han, runes[i]) && unicode.Is(unicode.Han, runes[i+1]) && unicode.Is(unicode.Han, runes[i+2]) {
				add(string(runes[i : i+3]))
			}
		}
		if len(terms) == 32 {
			break
		}
	}
	return strings.Join(terms, " OR ")
}

// Scope and owner predicates run before LIMIT so unrelated sessions cannot
// crowd the current user's matches out of the ranked result.
func (m *Module) keywordRecall(ctx context.Context, v recallVisibility, normalized string) (map[string]float64, error) {
	from, condition, order := "memories m", "instr(lower(m.content),?)>0", "m.importance DESC,m.updated_at DESC,m.id"
	term := normalized
	if match := recallMatchExpression(normalized); match != "" {
		from = "memory_fts_v3 JOIN memories m ON m.id=memory_fts_v3.memory_id"
		condition = "memory_fts_v3 MATCH ?"
		order = "memory_fts_v3.rank,m.importance DESC,m.id"
		term = match
	}
	args := append(append([]any{}, v.args...), term)
	rows, err := m.store.Query(ctx, "SELECT m.id FROM "+from+" WHERE "+v.where+" AND "+condition+" ORDER BY "+order+" LIMIT 64", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]float64{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out[id] = 0.85 - float64(len(out))/512
	}
	return out, rows.Err()
}

func recallKeys(scores map[string]float64) []string {
	keys := make([]string, 0, len(scores))
	for id := range scores {
		keys = append(keys, id)
	}
	sort.Strings(keys)
	return keys
}
