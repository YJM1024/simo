package tasks_test

import (
	"net/http"
	"os"
	"path/filepath"
	"testing"

	coretask "simo/internal/core/task"
)

func TestIntegrationI95ProjectionPlanApprovalWaitsForPhysicalWorkspaceAndKeepsPriorData(t *testing.T) {
	site := newTaskSite(t, nil)
	owner := site.child("批准后才开工")
	previous := site.launch(owner)
	previousArea := filepath.Join("main", "conversations", owner, "tasks", previous.ID, "data")
	const preserved = "previously accepted invoice"
	if err := os.WriteFile(filepath.Join(site.workspace, previousArea, "original.txt"), []byte(preserved), 0600); err != nil {
		t.Fatal(err)
	}
	proposal := site.plan(owner, coretask.TaskPlanInput{
		RequestText: "核对下一批发票", Steps: []string{"核对发票原件", "复核原始金额", "汇总凭证"},
	}).Plan
	if proposal == nil || proposal.Status != "pending" || proposal.PlanMessageID == "" {
		t.Fatalf("formal confirmation card was not created: %+v", proposal)
	}
	route := "/api/sessions/" + owner + "/task-plans/" + proposal.ID
	root := site.workspace
	backup := root + "-disconnected"
	if err := os.Rename(root, backup); err != nil {
		t.Fatal(err)
	}
	verifyStillPending := func() {
		t.Helper()
		failed := site.request("POST", route+"/confirm", nil, http.StatusInternalServerError)
		if failed.Plan != nil || len(failed.Tasks) != 0 || failed.Error == "" {
			t.Fatalf("confirmation returned a result without a usable task workspace: %+v", failed)
		}
		current := site.request("GET", route, nil, http.StatusOK).Plan
		if current == nil || current.Status != "pending" || current.DecidedAt != 0 || current.Attempt != 0 ||
			current.PlanMessageID != proposal.PlanMessageID || len(current.TaskIDs) != 0 {
			t.Fatalf("workspace failure consumed the original plan's confirmation: %+v", current)
		}
		page := site.request("GET", "/api/sessions/"+owner+"/tasks", nil, http.StatusOK)
		if len(page.Tasks) != 1 || page.Tasks[0].ID != previous.ID || page.Total != 1 {
			t.Fatalf("failure published provisional tasks or hid prior work: %+v", page)
		}
	}
	verifyStillPending()
	old := filepath.Join(backup, previousArea, "original.txt")
	if body, err := os.ReadFile(old); err != nil || string(body) != preserved {
		t.Fatalf("workspace failure changed the original file: %q (%v)", body, err)
	}
	if err := os.Rename(backup, root); err != nil {
		t.Fatal(err)
	}
	// An older restored workspace can contain a readable owner whose parent
	// row is missing. The approval must stay pending until the path is known.
	planSQL(t, site, "UPDATE sessions SET parent_id='old-missing-parent' WHERE id=?", owner)
	verifyStillPending()
	planSQL(t, site, "UPDATE sessions SET parent_id='main' WHERE id=?", owner)
	verified := site.request("POST", route+"/confirm", nil, http.StatusOK)
	if verified.Plan == nil || verified.Plan.Status != "confirmed" || verified.Plan.PlanMessageID != proposal.PlanMessageID ||
		len(verified.Tasks) != 1 || verified.Tasks[0].ID == previous.ID || len(verified.Plan.TaskIDs) != 1 || verified.Plan.TaskIDs[0] != verified.Tasks[0].ID {
		t.Fatalf("original confirmation did not create exactly one actual task after recovery: %+v", verified)
	}
	replayed := site.request("POST", route+"/confirm", nil, http.StatusOK)
	if len(replayed.Tasks) != 1 || replayed.Tasks[0].ID != verified.Tasks[0].ID {
		t.Fatalf("retry produced another task after an acknowledged confirmation: %+v", replayed)
	}
	for _, area := range []string{"code", "data", "output", "_internal"} {
		path := filepath.Join(root, "main", "conversations", owner, "tasks", verified.Tasks[0].ID, area)
		if info, err := os.Stat(path); err != nil || !info.IsDir() {
			t.Fatalf("the approved task was published without %s: %v", area, err)
		}
	}
	if body, err := os.ReadFile(filepath.Join(root, previousArea, "original.txt")); err != nil || string(body) != preserved {
		t.Fatalf("recovering the same plan changed prior workspace contents: %q (%v)", body, err)
	}
}
