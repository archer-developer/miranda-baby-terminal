package journal

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/archer-developer/miranda-baby-terminal/internal/config"
)

// stubCard records every call and answers from canned per-tool outputs —
// the narrow hand-written fake the family prefers over mocking frameworks.
type stubCard struct {
	calls []stubCall
	out   map[string]any
	err   error
}

type stubCall struct {
	tool string
	args map[string]any
}

func (s *stubCard) Call(_ context.Context, tool string, args any, out any) error {
	m, _ := args.(map[string]any)
	s.calls = append(s.calls, stubCall{tool: tool, args: m})
	if s.err != nil {
		return s.err
	}
	if v, ok := s.out[tool]; ok && out != nil {
		data, err := json.Marshal(v)
		if err != nil {
			return err
		}
		return json.Unmarshal(data, out)
	}
	return nil
}

func minsk(t *testing.T) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation("Europe/Minsk")
	require.NoError(t, err)
	return loc
}

func intPtr(v int) *int { return &v }

func TestParseCardTime_LocalAndRFC3339(t *testing.T) {
	loc := minsk(t)

	local, err := ParseCardTime("2026-12-12 14:20", loc)
	require.NoError(t, err)
	assert.Equal(t, "2026-12-12T14:20:00+03:00", FormatBrowser(local, loc))

	rfc, err := ParseCardTime("2026-12-12T11:20:00Z", loc)
	require.NoError(t, err)
	assert.Equal(t, "2026-12-12T14:20:00+03:00", FormatBrowser(rfc, loc))

	_, err = ParseCardTime("not a time", loc)
	assert.Error(t, err)
}

func TestComputeState_OpenFeedingDefinition(t *testing.T) {
	loc := minsk(t)
	now := time.Date(2026, 12, 12, 12, 0, 0, 0, loc)
	cardTime := func(offset time.Duration) string { return now.Add(offset).Format(cardTimeLayout) }

	cases := []struct {
		name    string
		feeding Feeding
		open    bool
	}{
		{"breast just started", Feeding{Type: "breast", StartedAt: cardTime(-10 * time.Minute), BreastSide: "left"}, true},
		{"bottle with eatenMl is never open", Feeding{Type: "formula", StartedAt: cardTime(-10 * time.Minute), EatenMl: intPtr(90)}, false},
		{"bottle with zero eatenMl is not open either", Feeding{Type: "expressed_milk", StartedAt: cardTime(-10 * time.Minute), EatenMl: intPtr(0)}, false},
		{"recorded minutes mean finished", Feeding{Type: "breast", StartedAt: cardTime(-10 * time.Minute), LeftMinutes: intPtr(10)}, false},
		{"ended means finished", Feeding{Type: "breast", StartedAt: cardTime(-30 * time.Minute), EndedAt: cardTime(-10 * time.Minute)}, false},
		{"water is instant, never open", Feeding{Type: "water", StartedAt: cardTime(-5 * time.Minute)}, false},
		{"solids is instant, never open", Feeding{Type: "solids", StartedAt: cardTime(-5 * time.Minute)}, false},
		{"older than 4h is not open", Feeding{Type: "breast", StartedAt: cardTime(-5 * time.Hour)}, false},
		{"exactly 4h is still open", Feeding{Type: "breast", StartedAt: cardTime(-4 * time.Hour)}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			state, err := ComputeState([]Feeding{tc.feeding}, nil, nil, nil, now, loc)
			require.NoError(t, err)
			if tc.open {
				assert.NotNil(t, state.OpenFeeding)
			} else {
				assert.Nil(t, state.OpenFeeding)
			}
		})
	}
}

func TestComputeState_MostRecentOpenFeedingWins(t *testing.T) {
	loc := minsk(t)
	now := time.Date(2026, 12, 12, 12, 0, 0, 0, loc)

	feedings := []Feeding{
		{FeedingID: "new", Type: "breast", StartedAt: now.Add(-5 * time.Minute).Format(cardTimeLayout)},
		{FeedingID: "old", Type: "formula", StartedAt: now.Add(-1 * time.Hour).Format(cardTimeLayout)},
	}
	state, err := ComputeState(feedings, nil, nil, nil, now, loc)
	require.NoError(t, err)
	require.NotNil(t, state.OpenFeeding)
	assert.Equal(t, "new", state.OpenFeeding.FeedingID)
	assert.Equal(t, 1, state.ExtraOpenFeedings)
}

func TestComputeState_StaleSleep(t *testing.T) {
	loc := minsk(t)
	now := time.Date(2026, 12, 12, 12, 0, 0, 0, loc)

	fresh := Sleep{SleepID: "fresh", Type: "nap", StartedAt: now.Add(-2 * time.Hour).Format(cardTimeLayout), Open: true}
	stale := Sleep{SleepID: "stale", Type: "night", StartedAt: now.Add(-17 * time.Hour).Format(cardTimeLayout), Open: true}

	state, err := ComputeState(nil, nil, []Sleep{fresh}, nil, now, loc)
	require.NoError(t, err)
	assert.NotNil(t, state.OpenSleep)
	assert.Nil(t, state.StaleSleep)

	state, err = ComputeState(nil, nil, []Sleep{stale}, nil, now, loc)
	require.NoError(t, err)
	assert.Nil(t, state.OpenSleep)
	require.NotNil(t, state.StaleSleep)
	assert.Equal(t, "stale", state.StaleSleep.SleepID)
}

func TestComputeState_ClosedSleepsAreNeverOpen(t *testing.T) {
	loc := minsk(t)
	now := time.Date(2026, 12, 12, 12, 0, 0, 0, loc)

	// Live regression: the card's list output carries no "open" flag, so a
	// closed sleep must be recognized by its endedAt alone — the newest
	// closed sleep used to be reported as open and finish then 409'd.
	closed := []Sleep{
		{SleepID: "nap", Type: "nap", StartedAt: now.Add(-2 * time.Hour).Format(cardTimeLayout), EndedAt: now.Add(-1 * time.Hour).Format(cardTimeLayout)},
		{SleepID: "night", Type: "night", StartedAt: now.Add(-20 * time.Hour).Format(cardTimeLayout), EndedAt: now.Add(-12 * time.Hour).Format(cardTimeLayout)},
	}
	state, err := ComputeState(nil, nil, closed, nil, now, loc)
	require.NoError(t, err)
	assert.Nil(t, state.OpenSleep)
	assert.Nil(t, state.StaleSleep)
	assert.NotEmpty(t, state.LastSleepEnd)

	// A closed sleep newer than the open one must not shadow it.
	withOpen := append([]Sleep{
		{SleepID: "closed-newer", Type: "nap", StartedAt: now.Add(-1 * time.Hour).Format(cardTimeLayout), EndedAt: now.Add(-30 * time.Minute).Format(cardTimeLayout)},
	}, closed...)
	withOpen = append(withOpen, Sleep{SleepID: "open-older", Type: "night", StartedAt: now.Add(-3 * time.Hour).Format(cardTimeLayout)})
	state, err = ComputeState(nil, nil, withOpen, nil, now, loc)
	require.NoError(t, err)
	require.NotNil(t, state.OpenSleep)
	assert.Equal(t, "open-older", state.OpenSleep.SleepID)
}

func TestComputeState_LastFields(t *testing.T) {
	loc := minsk(t)
	now := time.Date(2026, 12, 12, 12, 0, 0, 0, loc)

	feedings := []Feeding{
		{FeedingID: "open", Type: "breast", StartedAt: now.Add(-10 * time.Minute).Format(cardTimeLayout)},
		{FeedingID: "closed", Type: "formula", StartedAt: now.Add(-3 * time.Hour).Format(cardTimeLayout), EndedAt: now.Add(-2 * time.Hour).Format(cardTimeLayout), EatenMl: intPtr(90)},
	}
	diapers := []Diaper{{DiaperID: "d1", Type: "wet", ChangedAt: now.Add(-1 * time.Hour).Format(cardTimeLayout)}}
	sleeps := []Sleep{
		{SleepID: "open", Type: "nap", StartedAt: now.Add(-30 * time.Minute).Format(cardTimeLayout), Open: true},
		{SleepID: "closed", Type: "night", StartedAt: now.Add(-10 * time.Hour).Format(cardTimeLayout), EndedAt: now.Add(-4 * time.Hour).Format(cardTimeLayout)},
	}

	state, err := ComputeState(feedings, diapers, sleeps, nil, now, loc)
	require.NoError(t, err)
	require.NotNil(t, state.LastFeeding)
	assert.Equal(t, "closed", state.LastFeeding.FeedingID)
	require.NotNil(t, state.LastDiaper)
	assert.Equal(t, "d1", state.LastDiaper.DiaperID)
	assert.Equal(t, FormatBrowser(now.Add(-4*time.Hour), loc), state.LastSleepEnd)
	assert.Equal(t, FormatBrowser(now, loc), state.ServerTime)
}

func TestFetchState_WindowsAndIdentity(t *testing.T) {
	card := &stubCard{out: map[string]any{
		"medical.list_feedings": map[string]any{"entries": []any{}},
		"medical.list_diapers":  map[string]any{"entries": []any{}},
		"medical.list_sleeps":   map[string]any{"entries": []any{}},
		"medical.list_walks":    map[string]any{"entries": []any{}},
	}}
	child := config.ChildConfig{ID: "kid", Timezone: "Europe/Minsk"}
	now := time.Date(2026, 12, 12, 12, 0, 0, 0, minsk(t))

	_, err := FetchState(context.Background(), card, "alice", child, now)
	require.NoError(t, err)
	require.Len(t, card.calls, 4)

	byTool := map[string]map[string]any{}
	for _, c := range card.calls {
		byTool[c.tool] = c.args
		assert.Equal(t, "alice", c.args["userId"], "userId is the session user, never browser-set")
		assert.Equal(t, "kid", c.args["subjectId"])
		assert.Equal(t, 200, c.args["limit"])
	}
	assert.Equal(t, "2026-12-11", byTool["medical.list_feedings"]["from"])
	assert.Equal(t, "2026-12-12", byTool["medical.list_feedings"]["to"])
	assert.Equal(t, "2026-12-10", byTool["medical.list_sleeps"]["from"], "sleeps reach back two days")
	assert.Equal(t, "2026-12-10", byTool["medical.list_walks"]["from"], "walks reach back two days for a stale open one")
}

func TestLogFeeding_WrapsSingleEntry(t *testing.T) {
	card := &stubCard{out: map[string]any{
		"medical.log_feeding": map[string]any{"entries": []any{
			map[string]any{"feedingId": "f1", "type": "breast", "startedAt": "2026-12-12 12:00", "breastSide": "left"},
		}},
	}}

	f, err := LogFeeding(context.Background(), card, "alice", "kid", map[string]any{"type": "breast", "breastSide": "left"})
	require.NoError(t, err)
	assert.Equal(t, "f1", f.FeedingID)

	require.Len(t, card.calls, 1)
	entries, ok := card.calls[0].args["entries"].([]any)
	require.True(t, ok)
	assert.Len(t, entries, 1)
}

func TestFinishSleep_NoId(t *testing.T) {
	card := &stubCard{out: map[string]any{
		"medical.finish_sleep": map[string]any{"sleepId": "s1", "type": "nap", "startedAt": "2026-12-12 10:00", "endedAt": "2026-12-12 12:00"},
	}}

	_, err := FinishSleep(context.Background(), card, "alice", "kid", map[string]any{"wakeups": 2})
	require.NoError(t, err)
	args := card.calls[0].args
	assert.Equal(t, "alice", args["userId"])
	assert.Equal(t, "kid", args["subjectId"])
	assert.Equal(t, 2, args["wakeups"])
	assert.NotContains(t, args, "sleepId", "finish_sleep takes no id")
}

func TestDeleteEntry_Kinds(t *testing.T) {
	cases := []struct{ kind, tool, idField string }{
		{"feeding", "medical.delete_feeding", "feedingId"},
		{"diaper", "medical.delete_diaper", "diaperId"},
		{"sleep", "medical.delete_sleep", "sleepId"},
	}
	for _, tc := range cases {
		t.Run(tc.kind, func(t *testing.T) {
			card := &stubCard{out: map[string]any{tc.tool: map[string]any{"deleted": true}}}
			deleted, err := DeleteEntry(context.Background(), card, "alice", tc.kind, "x1")
			require.NoError(t, err)
			assert.True(t, deleted)
			assert.Equal(t, tc.tool, card.calls[0].tool)
			assert.Equal(t, "x1", card.calls[0].args[tc.idField])
			assert.NotContains(t, card.calls[0].args, "subjectId", "delete resolves ownership by id on the card")
		})
	}

	_, err := DeleteEntry(context.Background(), &stubCard{}, "alice", "vital", "x1")
	assert.ErrorContains(t, err, "unknown entry kind")
}

func TestComputeState_WalkOpenStaleAndLastEnd(t *testing.T) {
	loc := minsk(t)
	now := time.Date(2026, 12, 12, 12, 0, 0, 0, loc)
	cardTime := func(offset time.Duration) string { return now.Add(offset).Format(cardTimeLayout) }

	open, err := ComputeState(nil, nil, nil, []Walk{{WalkID: "w1", StartedAt: cardTime(-30 * time.Minute), Open: true}}, now, loc)
	require.NoError(t, err)
	require.NotNil(t, open.OpenWalk)
	assert.Nil(t, open.StaleWalk)
	assert.Equal(t, "w1", open.OpenWalk.WalkID)
	assert.Empty(t, open.LastWalkEnd, "an open walk is not a last end")

	stale, err := ComputeState(nil, nil, nil, []Walk{{WalkID: "w2", StartedAt: cardTime(-17 * time.Hour), Open: true}}, now, loc)
	require.NoError(t, err)
	assert.Nil(t, stale.OpenWalk)
	require.NotNil(t, stale.StaleWalk)
	assert.Equal(t, "w2", stale.StaleWalk.WalkID)

	closed, err := ComputeState(nil, nil, nil, []Walk{
		{WalkID: "open", StartedAt: cardTime(-10 * time.Minute), Open: true},
		{WalkID: "done", StartedAt: cardTime(-3 * time.Hour), EndedAt: cardTime(-2 * time.Hour)},
	}, now, loc)
	require.NoError(t, err)
	assert.NotEmpty(t, closed.LastWalkEnd)
	assert.Equal(t, FormatBrowser(now.Add(-2*time.Hour), loc), closed.LastWalkEnd)
}

func TestWalk_View(t *testing.T) {
	loc := minsk(t)
	w := Walk{WalkID: "w1", StartedAt: "2026-12-12 10:00", EndedAt: "2026-12-12 10:45", LoggedBy: "mom"}
	view, err := w.View(loc)
	require.NoError(t, err)
	assert.Equal(t, "2026-12-12T10:00:00+03:00", view.StartedAt)
	assert.Equal(t, "2026-12-12T10:45:00+03:00", view.EndedAt)
}

func TestDeleteEntry_Walk(t *testing.T) {
	card := &stubCard{out: map[string]any{"medical.delete_walk": map[string]any{"deleted": true}}}
	ok, err := DeleteEntry(context.Background(), card, "alice", "walk", "walk_1")
	require.NoError(t, err)
	assert.True(t, ok)
	require.Len(t, card.calls, 1)
	assert.Equal(t, "medical.delete_walk", card.calls[0].tool)
	assert.Equal(t, "walk_1", card.calls[0].args["walkId"])
}
