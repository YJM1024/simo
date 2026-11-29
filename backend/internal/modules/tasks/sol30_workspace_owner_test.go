package tasks

import (
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"slices"
	"testing"

	"simo/internal/platform/workspace"
)

func TestUnitTaskWorkspaceOwnerResolvesSessionLineageInTheWriterTransaction(t *testing.T) {
	type parentLink struct{ session, parent string }
	for _, tc := range []struct {
		name, owner string
		parents     []parentLink
		standalone  bool
		want        []string
		wantErr     error
	}{
		{name: "main", owner: " main ", want: []string{"main"}},
		{name: "nested", owner: " child ", parents: []parentLink{{"child", "parent"}, {"parent", "main"}},
			want: []string{"main", "parent", "child"}},
		{name: "standalone owner", owner: "independent", standalone: true, want: []string{"main", "independent"}},
		{name: "unknown owner", owner: "missing", wantErr: sql.ErrNoRows},
		{name: "cyclic tree", owner: "child", parents: []parentLink{{"child", "parent"}, {"parent", "child"}},
			wantErr: workspace.ErrInvalidSessionPath},
	} {
		t.Run(tc.name, func(t *testing.T) {
			u := taskUnitFixture(t)
			if !tc.standalone {
				u.SetSessions(planReadScope{})
			}
			u.mock.ExpectBegin()
			for _, edge := range tc.parents {
				u.mock.ExpectQuery("SELECT COALESCE.*FROM sessions WHERE id").WithArgs(edge.session).
					WillReturnRows(unitRows("parent", []driver.Value{edge.parent}))
			}
			if tc.standalone || errors.Is(tc.wantErr, sql.ErrNoRows) {
				u.mock.ExpectQuery("SELECT COALESCE.*FROM sessions WHERE id").WithArgs(tc.owner).
					WillReturnRows(unitRows("parent"))
			}
			if tc.wantErr == nil {
				u.mock.ExpectCommit()
			} else {
				u.mock.ExpectRollback()
			}
			var got []string
			err := u.store.Write(u.ctx, func(tx *sql.Tx) error {
				var err error
				got, err = u.sessionSegmentsTx(u.ctx, tx, tc.owner)
				return err
			})
			if !errors.Is(err, tc.wantErr) || !slices.Equal(got, tc.want) {
				t.Fatalf("lineage = %v, err = %v, want %v, %v", got, err, tc.want, tc.wantErr)
			}
			u.quiet(t)
		})
	}
}

func TestUnitTaskWorkspaceRejectsLineageBeyondLayoutDepth(t *testing.T) {
	u := taskUnitFixture(t)
	u.mock.ExpectBegin()
	for i := 0; i < workspace.MaxSessionDepth-1; i++ {
		u.mock.ExpectQuery("SELECT COALESCE.*FROM sessions WHERE id").WithArgs(fmt.Sprintf("session-%d", i)).
			WillReturnRows(unitRows("parent", []driver.Value{fmt.Sprintf("session-%d", i+1)}))
	}
	u.mock.ExpectRollback()
	err := u.store.Write(u.ctx, func(tx *sql.Tx) error {
		path, err := u.sessionSegmentsTx(u.ctx, tx, "session-0")
		if path != nil {
			t.Errorf("partial lineage = %v", path)
		}
		return err
	})
	if !errors.Is(err, workspace.ErrInvalidSessionPath) {
		t.Fatalf("depth error = %v", err)
	}
	u.quiet(t)
}
