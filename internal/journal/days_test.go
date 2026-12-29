package journal

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/archer-developer/miranda-baby-terminal/internal/config"
	"github.com/archer-developer/miranda-baby-terminal/internal/i18n"
)

// daysNow is a fixed local noon, so every window assertion is exact.
func daysNow(t *testing.T) (time.Time, *time.Location) {
	t.Helper()
	loc := minsk(t)
	return time.Date(2026, 12, 12, 12, 0, 0, 0, loc), loc
}

func TestComputeDays_CrossMidnightSleepSplit(t *testing.T) {
	now, loc := daysNow(t)
	// 22:00 yesterday → 06:00 today: 120 min yesterday, 360 today,
	// count and longest on the start day (S-32).
	sleeps := []Sleep{{
		SleepID: "s1", Type: "night",
		StartedAt: "2026-12-11 22:00", EndedAt: "2026-12-12 06:00",
	}}

	days, err := ComputeDays(nil, nil, sleeps, nil, now, now, loc, i18n.Strings("ru"))
	require.NoError(t, err)

	assert.Equal(t, 120, days.Yesterday.Sleep.TotalMinutes)
	assert.Equal(t, 120, days.Yesterday.Sleep.NightMinutes)
	assert.Equal(t, 1, days.Yesterday.Sleep.Count)
	assert.Equal(t, 480, days.Yesterday.Sleep.LongestMinutes)
	assert.Equal(t, 1440-120, days.Yesterday.AwakeMinutes)

	assert.Equal(t, 360, days.Today.Sleep.TotalMinutes)
	assert.Equal(t, 0, days.Today.Sleep.Count, "count goes to the start day")
	assert.Equal(t, 720-360, days.Today.AwakeMinutes, "today's window ends at now (S-31, S-36)")

	require.Len(t, days.Yesterday.Entries, 1)
	assert.Equal(t, "sleep", days.Yesterday.Entries[0].Kind)
	assert.Empty(t, days.Today.Entries)
}

func TestComputeDays_OpenSleepAddsElapsedCapped(t *testing.T) {
	now, loc := daysNow(t)
	sleeps := []Sleep{{SleepID: "s-open", Type: "nap", Open: true, StartedAt: "2026-12-12 08:00"}}

	days, err := ComputeDays(nil, nil, sleeps, nil, now, now, loc, i18n.Strings("ru"))
	require.NoError(t, err)

	assert.Equal(t, 240, days.Today.Sleep.TotalMinutes, "S-33: elapsed minutes up to now")
	assert.Equal(t, 240, days.Today.Sleep.NapMinutes)
	assert.Equal(t, 1, days.Today.Sleep.Count)
	require.NotNil(t, days.Today.Sleep.Open)
	assert.Equal(t, 240, days.Today.Sleep.Open.ElapsedMinutes)
	assert.Equal(t, 720-240, days.Today.AwakeMinutes)
}

func TestComputeDays_OpenSleepAcrossMidnight(t *testing.T) {
	now, loc := daysNow(t)
	// Started 20:00 yesterday, still open at noon: exactly 16 h — not
	// stale yet; minutes split 240/720, open marker on the start day.
	sleeps := []Sleep{{SleepID: "s-open", Type: "night", Open: true, StartedAt: "2026-12-11 20:00"}}

	days, err := ComputeDays(nil, nil, sleeps, nil, now, now, loc, i18n.Strings("ru"))
	require.NoError(t, err)

	assert.Equal(t, 240, days.Yesterday.Sleep.TotalMinutes)
	assert.Equal(t, 720, days.Today.Sleep.TotalMinutes)
	require.NotNil(t, days.Yesterday.Sleep.Open)
	assert.Equal(t, 960, days.Yesterday.Sleep.Open.ElapsedMinutes)
	assert.Nil(t, days.Today.Sleep.Open)
}

func TestComputeDays_StaleSleepAddsNothing(t *testing.T) {
	now, loc := daysNow(t)
	// Open for 16 h 01 min: stale — no totals, no open marker (S-29),
	// but still listed so the wake-up sheet can reach it.
	sleeps := []Sleep{{SleepID: "s-stale", Type: "night", Open: true, StartedAt: "2026-12-11 19:59"}}

	days, err := ComputeDays(nil, nil, sleeps, nil, now, now, loc, i18n.Strings("ru"))
	require.NoError(t, err)

	assert.Zero(t, days.Yesterday.Sleep.TotalMinutes)
	assert.Zero(t, days.Today.Sleep.TotalMinutes)
	assert.Zero(t, days.Yesterday.Sleep.Count)
	assert.Nil(t, days.Yesterday.Sleep.Open)
	assert.Nil(t, days.Today.Sleep.Open)
	assert.Equal(t, 1440, days.Yesterday.AwakeMinutes)

	require.Len(t, days.Yesterday.Entries, 1)
	assert.True(t, days.Yesterday.Entries[0].Unfinished)
}

func TestComputeDays_FeedingTotals(t *testing.T) {
	now, loc := daysNow(t)
	feedings := []Feeding{
		// Newest first, as the card lists them.
		{FeedingID: "f5", Type: "breast", BreastSide: "left", StartedAt: "2026-12-12 11:00"}, // open
		{FeedingID: "f4", Type: "solids", StartedAt: "2026-12-12 10:00", EndedAt: "2026-12-12 10:15",
			Foods: []Food{{Food: "кабачок", EatenG: intPtr(50)}, {Food: "яблоко"}}},
		{FeedingID: "f3", Type: "water", StartedAt: "2026-12-12 09:00", EndedAt: "2026-12-12 09:00", EatenMl: intPtr(30)},
		{FeedingID: "f2", Type: "formula", StartedAt: "2026-12-12 07:00", EndedAt: "2026-12-12 07:20",
			EatenMl: intPtr(120), OfferedMl: intPtr(150), FormulaName: "Nutrilon"},
		{FeedingID: "f1", Type: "breast", BreastSide: "both", StartedAt: "2026-12-12 05:00", EndedAt: "2026-12-12 05:25",
			LeftMinutes: intPtr(10), RightMinutes: intPtr(15)},
	}

	days, err := ComputeDays(feedings, nil, nil, nil, now, now, loc, i18n.Strings("ru"))
	require.NoError(t, err)
	fs := days.Today.Feedings

	assert.Equal(t, 5, fs.Count, "count includes the open feeding")
	assert.Equal(t, 2, fs.ByType["breast"])
	assert.Equal(t, 10, fs.BreastMinutes.Left)
	assert.Equal(t, 15, fs.BreastMinutes.Right)
	assert.Equal(t, 120, fs.Ml["formula"])
	assert.Equal(t, 30, fs.Ml["water"])
	assert.Equal(t, 0, fs.Ml["expressed_milk"])
	assert.Equal(t, 50, fs.SolidsGrams, "foods without grams add nothing")
	assert.Equal(t, "2026-12-12T11:00:00+03:00", fs.LastAt)
	require.NotNil(t, fs.Open)
	assert.Equal(t, "f5", fs.Open.FeedingID)
}

func TestComputeDays_DiapersAndChronologicalEntries(t *testing.T) {
	now, loc := daysNow(t)
	diapers := []Diaper{
		{DiaperID: "d2", Type: "dirty", ChangedAt: "2026-12-12 10:00", StoolColor: "yellow", StoolConsistency: "soft"},
		{DiaperID: "d1", Type: "wet", ChangedAt: "2026-12-12 08:00"},
	}
	feedings := []Feeding{
		{FeedingID: "f1", Type: "water", StartedAt: "2026-12-12 09:00", EndedAt: "2026-12-12 09:00", EatenMl: intPtr(30)},
	}

	days, err := ComputeDays(feedings, diapers, nil, nil, now, now, loc, i18n.Strings("ru"))
	require.NoError(t, err)

	assert.Equal(t, 2, days.Today.Diapers.Count)
	assert.Equal(t, 1, days.Today.Diapers.ByType["wet"])
	assert.Equal(t, 1, days.Today.Diapers.ByType["dirty"])
	assert.Equal(t, "2026-12-12T10:00:00+03:00", days.Today.Diapers.LastAt)

	require.Len(t, days.Today.Entries, 3)
	assert.Equal(t, "d1", days.Today.Entries[0].ID)
	assert.Equal(t, "f1", days.Today.Entries[1].ID)
	assert.Equal(t, "water", days.Today.Entries[1].Type, "feeding entries carry their type for the detail sheet")
	assert.Equal(t, "d2", days.Today.Entries[2].ID)
	assert.Equal(t, "Грязный (жёлтый, мягкий)", days.Today.Entries[2].Summary)
}

func TestComputeDays_DayWindowsUseChildTimezone(t *testing.T) {
	now, loc := daysNow(t)
	// 23:50 yesterday and 00:10 today local: different days (S-31).
	feedings := []Feeding{
		{FeedingID: "f-today", Type: "water", StartedAt: "2026-12-12 00:10", EndedAt: "2026-12-12 00:10", EatenMl: intPtr(10)},
		{FeedingID: "f-yest", Type: "water", StartedAt: "2026-12-11 23:50", EndedAt: "2026-12-11 23:50", EatenMl: intPtr(20)},
	}

	days, err := ComputeDays(feedings, nil, nil, nil, now, now, loc, i18n.Strings("ru"))
	require.NoError(t, err)

	assert.Equal(t, "2026-12-12", days.Today.Date)
	assert.Equal(t, "2026-12-11", days.Yesterday.Date)
	assert.Equal(t, 1, days.Today.Feedings.Count)
	assert.Equal(t, 10, days.Today.Feedings.Ml["water"])
	assert.Equal(t, 1, days.Yesterday.Feedings.Count)
	assert.Equal(t, 20, days.Yesterday.Feedings.Ml["water"])
}

func TestComputeDays_SummariesLocalized(t *testing.T) {
	now, loc := daysNow(t)
	feedings := []Feeding{
		{FeedingID: "f-open", Type: "breast", BreastSide: "left", StartedAt: "2026-12-12 11:30"},
		{FeedingID: "f-breast", Type: "breast", BreastSide: "both", StartedAt: "2026-12-12 06:00", EndedAt: "2026-12-12 06:25",
			LeftMinutes: intPtr(10), RightMinutes: intPtr(15)},
	}

	ru, err := ComputeDays(feedings, nil, nil, nil, now, now, loc, i18n.Strings("ru"))
	require.NoError(t, err)
	en, err := ComputeDays(feedings, nil, nil, nil, now, now, loc, i18n.Strings("en"))
	require.NoError(t, err)

	// Entries are chronological: the finished breast first, the open one last.
	assert.Equal(t, "Грудь (обе) · 10 + 15 мин", ru.Today.Entries[0].Summary)
	assert.Equal(t, "Грудь (левая) · без окончания", ru.Today.Entries[1].Summary)
	assert.True(t, ru.Today.Entries[1].Unfinished)
	assert.Equal(t, "Breast (both) · 10 + 15 min", en.Today.Entries[0].Summary)
	assert.Equal(t, "Breast (left) · no end time", en.Today.Entries[1].Summary)
}

func TestComputeDays_PastAnchorPair(t *testing.T) {
	now, loc := daysNow(t) // 2026-12-12 12:00
	anchor := time.Date(2026, 12, 8, 9, 0, 0, 0, loc)
	// A sleep across the pair's midnight: 60 min on the older day, 120 on
	// the newer one; the newer day is a full day, not a window up to now.
	sleeps := []Sleep{{
		SleepID: "s1", Type: "night",
		StartedAt: "2026-12-07 23:00", EndedAt: "2026-12-08 02:00",
	}}
	feedings := []Feeding{
		{FeedingID: "f1", Type: "water", StartedAt: "2026-12-08 09:00", EndedAt: "2026-12-08 09:00", EatenMl: intPtr(30)},
	}

	days, err := ComputeDays(feedings, nil, sleeps, nil, now, anchor, loc, i18n.Strings("ru"))
	require.NoError(t, err)

	assert.Equal(t, "2026-12-08", days.Today.Date)
	assert.Equal(t, "2026-12-07", days.Yesterday.Date)
	assert.Equal(t, 60, days.Yesterday.Sleep.TotalMinutes)
	assert.Equal(t, 120, days.Today.Sleep.TotalMinutes)
	assert.Equal(t, 1440-120, days.Today.AwakeMinutes, "a past newer day is a full day")
	assert.Equal(t, 1440-60, days.Yesterday.AwakeMinutes)
	assert.Equal(t, 1, days.Today.Feedings.Count)
}

func TestFetchDays_WindowsLimitAndTruncated(t *testing.T) {
	now, loc := daysNow(t)
	card := &stubCard{out: map[string]any{
		"medical.list_feedings": map[string]any{"entries": []any{}, "truncated": false},
		"medical.list_diapers":  map[string]any{"entries": []any{}, "truncated": false},
		"medical.list_sleeps":   map[string]any{"entries": []any{}, "truncated": true},
		"medical.list_walks":    map[string]any{"entries": []any{}, "truncated": false},
	}}
	child := config.ChildConfig{ID: "kid", Timezone: "Europe/Minsk"}

	days, err := FetchDays(context.Background(), card, "alice", child, now, time.Time{}, i18n.Strings("ru"))
	require.NoError(t, err)

	assert.True(t, days.Today.Incomplete, "S-35: truncated sets incomplete")
	assert.True(t, days.Yesterday.Incomplete)
	assert.Equal(t, now.In(loc).Format(time.RFC3339), days.GeneratedAt)

	require.Len(t, card.calls, 4)
	byTool := map[string]stubCall{}
	for _, c := range card.calls {
		byTool[c.tool] = c
	}
	assert.Equal(t, "2026-12-11", byTool["medical.list_feedings"].args["from"])
	assert.Equal(t, "2026-12-12", byTool["medical.list_feedings"].args["to"])
	assert.Equal(t, "2026-12-11", byTool["medical.list_diapers"].args["from"])
	assert.Equal(t, "2026-12-10", byTool["medical.list_sleeps"].args["from"], "S-34: sleeps from yesterday-1")
	assert.Equal(t, "2026-12-12", byTool["medical.list_sleeps"].args["to"])
	assert.Equal(t, "2026-12-11", byTool["medical.list_walks"].args["from"])
	assert.Equal(t, "2026-12-12", byTool["medical.list_walks"].args["to"])
	for _, c := range card.calls {
		assert.Equal(t, 200, c.args["limit"])
		assert.Equal(t, "alice", c.args["userId"])
		assert.Equal(t, "kid", c.args["subjectId"])
	}
}

func TestComputeDays_Walks(t *testing.T) {
	now, loc := daysNow(t) // 2026-12-12 12:00
	walks := []Walk{
		{WalkID: "w1", StartedAt: "2026-12-12 10:00", EndedAt: "2026-12-12 10:45"},
		{WalkID: "w2", StartedAt: "2026-12-12 11:30", Open: true},
		{WalkID: "w3", StartedAt: "2026-12-11 16:00", EndedAt: "2026-12-11 16:30"},
	}
	days, err := ComputeDays(nil, nil, nil, walks, now, now, loc, i18n.Strings("ru"))
	require.NoError(t, err)

	assert.Equal(t, 2, days.Today.Walks.Count)
	assert.Equal(t, 75, days.Today.Walks.TotalMinutes, "45 min closed + 30 min open elapsed")
	require.NotNil(t, days.Today.Walks.Open)
	assert.Equal(t, 30, days.Today.Walks.Open.ElapsedMinutes)
	assert.Equal(t, 1, days.Yesterday.Walks.Count)
	assert.Equal(t, 30, days.Yesterday.Walks.TotalMinutes)

	byID := map[string]DayEntry{}
	for _, e := range days.Today.Entries {
		byID[e.ID] = e
	}
	assert.Equal(t, "walk", byID["w1"].Kind)
	assert.Equal(t, "Прогулка · 45 мин", byID["w1"].Summary)
	assert.True(t, byID["w2"].Unfinished)
	assert.Equal(t, "Прогулка · без окончания", byID["w2"].Summary)
}
