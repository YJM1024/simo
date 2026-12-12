package chat

import (
	"context"
	"errors"
	"net/http"
	"reflect"
	"testing"

	coretask "simo/internal/core/task"
)

type teamBoardReaderStub struct {
	coretask.Service
	seen string
	data map[string]any
	err  error
}

func (s *teamBoardReaderStub) TeamBoardForAction(_ context.Context, sessionID string) (map[string]any, error) {
	s.seen = sessionID
	return s.data, s.err
}

func TestUnitTeamBoardActionRequiresSessionAndProjectionReader(t *testing.T) {
	var actionErr *actionError
	if _, err := (&Module{}).executeTeamBoardAction(t.Context(), " "); !errors.As(err, &actionErr) || actionErr.Status != http.StatusBadRequest {
		t.Fatalf("blank session context was accepted: %v", err)
	}
	if _, err := (&Module{}).executeTeamBoardAction(t.Context(), "main"); !errors.As(err, &actionErr) || actionErr.Status != http.StatusNotImplemented {
		t.Fatalf("missing board reader was not reported: %v", err)
	}
	port := &teamBoardReaderStub{data: map[string]any{"ok": true, "members": []any{}}}
	m := &Module{taskSvc: port}
	got, err := m.executeTeamBoardAction(t.Context(), " main ")
	if err != nil || !reflect.DeepEqual(got, port.data) || port.seen != "main" {
		t.Fatalf("board reader received unexpected scope/result: value=%v err=%v session=%q", got, err, port.seen)
	}
	port.err = errors.New("private store detail")
	got, err = m.executeTeamBoardAction(t.Context(), "main")
	if got != nil || !errors.As(err, &actionErr) || actionErr.Status != http.StatusInternalServerError || actionErr.Message == port.err.Error() {
		t.Fatalf("board storage error was not sanitized: value=%v err=%v", got, err)
	}
}
