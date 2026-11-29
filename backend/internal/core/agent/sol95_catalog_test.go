package agent

import "testing"

func TestUnitAgentCatalogProvidesStableIdentitiesAndCopiesTopLevelEntries(t *testing.T) {
	catalog := List()
	if len(catalog) == 0 || catalog[0].ID != DefaultID {
		t.Fatalf("default agent missing from catalog: %+v", catalog)
	}
	seen := map[string]bool{}
	for _, entry := range catalog {
		if entry.ID == "" || entry.Name == "" || len(entry.Tools) == 0 || seen[entry.ID] || !Exists(entry.ID) {
			t.Fatalf("invalid catalog entry: %+v", entry)
		}
		seen[entry.ID] = true
		got, ok := Find(entry.ID)
		if !ok || got.Name != entry.Name || got.Role != entry.Role || got.Icon != entry.Icon {
			t.Fatalf("lookup %q returned %+v, %v", entry.ID, got, ok)
		}
	}
	catalog[0].ID = "modified"
	catalog[0].Name = "name changed"
	def, ok := Find(DefaultID)
	if !ok || def.ID != DefaultID || def.Name == "name changed" || List()[0].ID != "simo" {
		t.Fatalf("caller changed the top-level catalog: %+v, %v", def, ok)
	}
	if got, ok := Find("unknown"); ok || got.ID != "" || Exists("unknown") {
		t.Fatalf("unknown agent resolved: %+v, %v", got, ok)
	}
}
