package guard

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type stubMutation struct {
	state       map[string]int
	nextVal     int
	applied     bool
	applyErr    error
	noChange    bool
	requireUser bool
}

func (m *stubMutation) Load(_ context.Context) (map[string]int, error) {
	cp := make(map[string]int, len(m.state))
	for k, v := range m.state {
		cp[k] = v
	}
	return cp, nil
}

func (m *stubMutation) Plan(cur map[string]int) (PlanResult[map[string]int], error) {
	if m.noChange || cur["v"] == m.nextVal {
		return PlanResult[map[string]int]{Next: cur}, nil
	}
	next := map[string]int{"v": m.nextVal}
	return PlanResult[map[string]int]{
		Next:                  next,
		Summary:               "update v",
		Changes:               []Change{{Field: "v", Before: cur["v"], After: m.nextVal}},
		RequiresHumanApproval: m.requireUser,
	}, nil
}

func (m *stubMutation) Apply(_ context.Context, _, next map[string]int) (any, error) {
	if m.applyErr != nil {
		return nil, m.applyErr
	}
	m.applied = true
	m.state = next
	return map[string]int{"v": next["v"]}, nil
}

func TestGuardTwoStepLifecycleAndSecurityControls(t *testing.T) {
	secret := []byte("0123456789abcdef0123456789abcdef")
	now := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	g := New(secret, 5*time.Minute)
	g.now = func() time.Time { return now }

	ctx := context.Background()
	args := map[string]any{"v": 2}

	t.Run("no_changes short-circuits without token", func(t *testing.T) {
		m := &stubMutation{state: map[string]int{"v": 2}, nextVal: 2}
		res, err := Run(ctx, g, "tool_a", "caller_1", args, "", m)
		require.NoError(t, err)
		assert.Equal(t, "no_changes", res.Status)
		assert.Empty(t, res.ConfirmToken)
		assert.False(t, m.applied)
	})

	t.Run("preview then confirm succeeds", func(t *testing.T) {
		m := &stubMutation{state: map[string]int{"v": 1}, nextVal: 2, requireUser: true}
		prev, err := Run(ctx, g, "tool_a", "caller_1", args, "", m)
		require.NoError(t, err)
		require.Equal(t, "preview", prev.Status)
		require.NotEmpty(t, prev.ConfirmToken)
		assert.True(t, prev.RequiresHumanApproval)
		assert.False(t, m.applied)

		applied, err := Run(ctx, g, "tool_a", "caller_1", args, prev.ConfirmToken, m)
		require.NoError(t, err)
		assert.Equal(t, "applied", applied.Status)
		assert.True(t, m.applied)
		assert.Equal(t, 2, m.state["v"])
	})

	t.Run("rejects tampered signature, wrong tool, cross-caller replay, changed args, expiry, and state drift", func(t *testing.T) {
		m := &stubMutation{state: map[string]int{"v": 1}, nextVal: 2}
		prev, err := Run(ctx, g, "tool_a", "caller_1", args, "", m)
		require.NoError(t, err)
		token := prev.ConfirmToken

		// Tampered signature
		_, err = Run(ctx, g, "tool_a", "caller_1", args, token+"tamper", m)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "signature")

		// Wrong tool replay
		_, err = Run(ctx, g, "tool_b", "caller_1", args, token, m)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "issued for")

		// Cross-caller replay
		_, err = Run(ctx, g, "tool_a", "caller_2", args, token, m)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "different access token caller")

		// Arguments mutated after preview
		_, err = Run(ctx, g, "tool_a", "caller_1", map[string]any{"v": 999}, token, m)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "arguments changed")

		// Optimistic lock mismatch (concurrent change)
		m.state["v"] = 7
		_, err = Run(ctx, g, "tool_a", "caller_1", args, token, m)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "optimistic lock")
		m.state["v"] = 1

		// Expired token
		g.now = func() time.Time { return now.Add(6 * time.Minute) }
		_, err = Run(ctx, g, "tool_a", "caller_1", args, token, m)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "expired")
		assert.False(t, m.applied)
	})

	t.Run("missing caller fails closed", func(t *testing.T) {
		m := &stubMutation{state: map[string]int{"v": 1}, nextVal: 2}
		_, err := Run(ctx, g, "tool_a", "", args, "", m)
		require.Error(t, err)
	})

	t.Run("apply error is propagated", func(t *testing.T) {
		g.now = func() time.Time { return now }
		m := &stubMutation{state: map[string]int{"v": 1}, nextVal: 2, applyErr: errors.New("upstream failed")}
		prev, err := Run(ctx, g, "tool_a", "caller_1", args, "", m)
		require.NoError(t, err)
		_, err = Run(ctx, g, "tool_a", "caller_1", args, prev.ConfirmToken, m)
		require.ErrorContains(t, err, "upstream failed")
	})
}
