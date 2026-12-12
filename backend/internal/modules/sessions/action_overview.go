package sessions

import "context"

// OverviewForAction shares the session overview implementation with the
// public session routes.
func (m *Module) OverviewForAction(ctx context.Context, sessionID string, refresh bool) (any, error) {
	if refresh {
		return m.refreshOverview(ctx, sessionID)
	}
	if _, err := m.Get(ctx, sessionID); err != nil {
		return nil, err
	}
	return m.getOverview(ctx, sessionID)
}
