package chat

import (
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	coreTask "simo/internal/core/task"
)

func TestUnitP4ApprovedFileGenerationErrorFailsTaskResume(t *testing.T) {
	f := unitLoop(t)
	task := coreTask.Task{ID: "file-task", SessionID: "owner", Attempt: 1}
	const result = "Error: 需要 html 或 markdown (code=bad_arguments)"
	f.m.perms.set("owner", permissionSettings{Sandbox: sandboxWorkspaceWrite, Approval: approvalAsk})
	expectApprovalDispatch(f, task, approvalDispatchRows().
		AddRow("approval-file", "make_pdf", `{}`, sandboxWorkspaceWrite, "approved", "", "ready", "task_confirmation"))
	f.sql.ExpectBegin()
	f.sql.ExpectExec("UPDATE approvals SET dispatch_state='executing'").WithArgs("approval-file").
		WillReturnResult(sqlmock.NewResult(0, 1))
	f.sql.ExpectCommit()
	f.write("UPDATE approvals SET result=", result, "approval-file")

	history, err := f.m.resumeTaskTools(t.Context(), task, nil)
	if err == nil || !strings.Contains(err.Error(), "文件生成失败") || history != nil {
		t.Fatalf("approved generator error was treated as a resumable success: history=%+v err=%v", history, err)
	}
}
