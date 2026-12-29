package httpserver

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func authCookie() *http.Cookie {
	return &http.Cookie{Name: sessionCookie, Value: "tok-alice"}
}

// seedOpenEntities puts an open feeding and an open sleep into the fake
// card's lists, timed relative to now in the child's zone.
func seedOpenEntities(t *testing.T, env *testEnv) {
	t.Helper()
	loc, err := time.LoadLocation("Europe/Minsk")
	require.NoError(t, err)
	now := time.Now().In(loc)
	env.card.lists["medical.list_feedings"] = []any{
		map[string]any{"feedingId": "f-open", "type": "breast", "breastSide": "left",
			"startedAt": now.Add(-10 * time.Minute).Format("2006-01-02 15:04")},
	}
	env.card.lists["medical.list_sleeps"] = []any{
		map[string]any{"sleepId": "s-open", "type": "nap", "open": true,
			"startedAt": now.Add(-30 * time.Minute).Format("2006-01-02 15:04")},
	}
}

func TestState_OpenEntities(t *testing.T) {
	env := newTestEnv(t, kidChildren())
	seedOpenEntities(t, env)

	rec := doJSON(t, env.handler, http.MethodGet, "/api/state?child=kid", "", authCookie())
	require.Equal(t, http.StatusOK, rec.Code)

	var state struct {
		ServerTime  string `json:"serverTime"`
		OpenFeeding *struct {
			FeedingID string `json:"feedingId"`
		} `json:"openFeeding"`
		OpenSleep *struct {
			SleepID string `json:"sleepId"`
		} `json:"openSleep"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &state))
	assert.NotEmpty(t, state.ServerTime)
	require.NotNil(t, state.OpenFeeding)
	assert.Equal(t, "f-open", state.OpenFeeding.FeedingID)
	require.NotNil(t, state.OpenSleep)
	assert.Equal(t, "s-open", state.OpenSleep.SleepID)
}

func TestState_ChildSelection(t *testing.T) {
	env := newTestEnv(t, twoChildren())

	rec := doJSON(t, env.handler, http.MethodGet, "/api/state", "", authCookie())
	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Equal(t, "CHILD_REQUIRED", errorCode(t, rec))

	rec = doJSON(t, env.handler, http.MethodGet, "/api/state?child=nope", "", authCookie())
	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Equal(t, "UNKNOWN_CHILD", errorCode(t, rec))

	rec = doJSON(t, env.handler, http.MethodGet, "/api/state?child=kid", "", authCookie())
	assert.Equal(t, http.StatusOK, rec.Code)
}

func TestState_IdentityIsServerSide(t *testing.T) {
	env := newTestEnv(t, kidChildren())

	rec := doJSON(t, env.handler, http.MethodGet, "/api/state?child=kid", "", authCookie())
	require.Equal(t, http.StatusOK, rec.Code)

	calls := env.card.callsFor("medical.list_feedings")
	require.Len(t, calls, 1)
	assert.Equal(t, "alice", calls[0].args["userId"], "userId comes from the session, never the browser")
	assert.Equal(t, "kid", calls[0].args["subjectId"])
}

func TestState_RequiresSession(t *testing.T) {
	env := newTestEnv(t, kidChildren())
	rec := doJSON(t, env.handler, http.MethodGet, "/api/state?child=kid", "")
	assert.Equal(t, http.StatusUnauthorized, rec.Code)
}

func TestFeedingStart_BreastOpensWithoutQuantities(t *testing.T) {
	env := newTestEnv(t, kidChildren())

	rec := doJSON(t, env.handler, http.MethodPost, "/api/feedings/start?child=kid",
		`{"type":"breast","breastSide":"left"}`, authCookie())
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Body.String(), `"feedingId":"f-new"`)

	calls := env.card.callsFor("medical.log_feeding")
	require.Len(t, calls, 1)
	entries := calls[0].args["entries"].([]any)
	entry := entries[0].(map[string]any)
	assert.Equal(t, "breast", entry["type"])
	assert.Equal(t, "left", entry["breastSide"])
	assert.NotContains(t, entry, "endedAt", "a start is open until finish (S-24)")
	assert.NotContains(t, entry, "leftMinutes")
	assert.NotContains(t, entry, "eatenMl")
}

func TestFeedingStart_RejectsInstantTypes(t *testing.T) {
	env := newTestEnv(t, kidChildren())
	for _, typ := range []string{"water", "solids"} {
		rec := doJSON(t, env.handler, http.MethodPost, "/api/feedings/start?child=kid",
			fmt.Sprintf(`{"type":%q}`, typ), authCookie())
		assert.Equal(t, http.StatusBadRequest, rec.Code, typ)
	}
	assert.Empty(t, env.card.callsFor("medical.log_feeding"))
}

func TestFeedingFinish_ConflictMapsTo409(t *testing.T) {
	env := newTestEnv(t, kidChildren())
	env.card.errCode["medical.finish_feeding"] = "INVALID_FEEDING"

	rec := doJSON(t, env.handler, http.MethodPost, "/api/feedings/finish?child=kid",
		`{"feedingId":"f-open"}`, authCookie())
	assert.Equal(t, http.StatusConflict, rec.Code)
	assert.Equal(t, "STATE_CONFLICT", errorCode(t, rec))
	assert.Contains(t, rec.Body.String(), `"cause":"INVALID_FEEDING"`)
}

func TestFeedingFinish_RequiresId(t *testing.T) {
	env := newTestEnv(t, kidChildren())
	rec := doJSON(t, env.handler, http.MethodPost, "/api/feedings/finish?child=kid", `{}`, authCookie())
	assert.Equal(t, http.StatusBadRequest, rec.Code)
}

func TestFeedingInstant_Water(t *testing.T) {
	env := newTestEnv(t, kidChildren())

	rec := doJSON(t, env.handler, http.MethodPost, "/api/feedings?child=kid",
		`{"type":"water","eatenMl":30}`, authCookie())
	require.Equal(t, http.StatusOK, rec.Code)

	calls := env.card.callsFor("medical.log_feeding")
	require.Len(t, calls, 1)
	entry := calls[0].args["entries"].([]any)[0].(map[string]any)
	assert.Equal(t, "water", entry["type"])
	assert.Equal(t, float64(30), entry["eatenMl"])
}

func TestDiaper_LogAndInputErrorMapping(t *testing.T) {
	env := newTestEnv(t, kidChildren())

	rec := doJSON(t, env.handler, http.MethodPost, "/api/diapers?child=kid", `{"type":"wet"}`, authCookie())
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Body.String(), `"diaperId":"d-new"`)

	env.card.errCode["medical.log_diaper"] = "INVALID_DIAPER"
	rec = doJSON(t, env.handler, http.MethodPost, "/api/diapers?child=kid",
		`{"type":"wet","stoolColor":"yellow"}`, authCookie())
	assert.Equal(t, http.StatusUnprocessableEntity, rec.Code, "diaper logs are input routes: 422, not 409")
	assert.Equal(t, "INVALID_DIAPER", errorCode(t, rec))
}

func TestSleepStart_DefaultsToAuto(t *testing.T) {
	env := newTestEnv(t, kidChildren())

	rec := doJSON(t, env.handler, http.MethodPost, "/api/sleeps/start?child=kid", `{}`, authCookie())
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Body.String(), `"open":true`)

	calls := env.card.callsFor("medical.log_sleep")
	require.Len(t, calls, 1)
	entry := calls[0].args["entries"].([]any)[0].(map[string]any)
	assert.Equal(t, "auto", entry["type"])
	assert.NotContains(t, entry, "endedAt")
}

func TestSleepFinish_TakesNoId(t *testing.T) {
	env := newTestEnv(t, kidChildren())

	rec := doJSON(t, env.handler, http.MethodPost, "/api/sleeps/finish?child=kid", `{"wakeups":2}`, authCookie())
	require.Equal(t, http.StatusOK, rec.Code)

	calls := env.card.callsFor("medical.finish_sleep")
	require.Len(t, calls, 1)
	assert.Equal(t, "alice", calls[0].args["userId"])
	assert.Equal(t, "kid", calls[0].args["subjectId"])
	assert.Equal(t, float64(2), calls[0].args["wakeups"])
	assert.NotContains(t, calls[0].args, "sleepId")
}

func TestDeleteEntry_MapsKindAndTool(t *testing.T) {
	env := newTestEnv(t, kidChildren())

	rec := doJSON(t, env.handler, http.MethodDelete, "/api/entries/feeding/f1", "", authCookie())
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Body.String(), `"deleted":true`)

	calls := env.card.callsFor("medical.delete_feeding")
	require.Len(t, calls, 1)
	assert.Equal(t, "f1", calls[0].args["feedingId"])
	assert.Equal(t, "alice", calls[0].args["userId"])

	rec = doJSON(t, env.handler, http.MethodDelete, "/api/entries/vital/x1", "", authCookie())
	assert.Equal(t, http.StatusBadRequest, rec.Code)
}

func TestClientLog_CapAndNoContent(t *testing.T) {
	env := newTestEnv(t, kidChildren())

	event := `{"ts":"2026-12-12T12:00:00Z","screen":"main","action":"tap"}`
	body := `{"events":[` + event + `]}`
	rec := doJSON(t, env.handler, http.MethodPost, "/api/client-log", body, authCookie())
	assert.Equal(t, http.StatusNoContent, rec.Code)

	many := `{"events":[`
	for i := range 51 {
		if i > 0 {
			many += ","
		}
		many += event
	}
	many += `]}`
	rec = doJSON(t, env.handler, http.MethodPost, "/api/client-log", many, authCookie())
	assert.Equal(t, http.StatusBadRequest, rec.Code)
}

func TestWalk_StartFinishDelete(t *testing.T) {
	env := newTestEnv(t, kidChildren())

	rec := doJSON(t, env.handler, http.MethodPost, "/api/walks/start?child=kid", `{}`, authCookie())
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Body.String(), `"walkId":"walk-new"`)
	assert.Contains(t, rec.Body.String(), `"open":true`)

	calls := env.card.callsFor("medical.log_walk")
	require.Len(t, calls, 1)
	entries := calls[0].args["entries"].([]any)
	entry := entries[0].(map[string]any)
	assert.NotContains(t, entry, "endedAt", "a walk start is open until finish")

	rec = doJSON(t, env.handler, http.MethodPost, "/api/walks/finish?child=kid", `{}`, authCookie())
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Body.String(), `"walkId":"walk-open"`)

	rec = doJSON(t, env.handler, http.MethodDelete, "/api/entries/walk/walk-open?child=kid", "", authCookie())
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Body.String(), `"deleted":true`)
	assert.Len(t, env.card.callsFor("medical.delete_walk"), 1)
}

func TestWalk_StartConflictMapsTo409(t *testing.T) {
	env := newTestEnv(t, kidChildren())
	env.card.errCode["medical.log_walk"] = "INVALID_WALK"

	rec := doJSON(t, env.handler, http.MethodPost, "/api/walks/start?child=kid", `{}`, authCookie())
	assert.Equal(t, http.StatusConflict, rec.Code)
	assert.Equal(t, "STATE_CONFLICT", errorCode(t, rec))
	assert.Contains(t, rec.Body.String(), `"cause":"INVALID_WALK"`)
}

func TestState_OpenWalkAndStaleWalk(t *testing.T) {
	env := newTestEnv(t, kidChildren())
	loc, err := time.LoadLocation("Europe/Minsk")
	require.NoError(t, err)
	now := time.Now().In(loc)
	env.card.lists["medical.list_walks"] = []any{
		map[string]any{"walkId": "w-open", "open": true,
			"startedAt": now.Add(-20 * time.Minute).Format("2006-01-02 15:04")},
	}
	rec := doJSON(t, env.handler, http.MethodGet, "/api/state?child=kid", "", authCookie())
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Body.String(), `"openWalk"`)
	assert.Contains(t, rec.Body.String(), `"w-open"`)

	env.card.lists["medical.list_walks"] = []any{
		map[string]any{"walkId": "w-stale", "open": true,
			"startedAt": now.Add(-17 * time.Hour).Format("2006-01-02 15:04")},
	}
	rec = doJSON(t, env.handler, http.MethodGet, "/api/state?child=kid", "", authCookie())
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Body.String(), `"staleWalk"`)
	assert.NotContains(t, rec.Body.String(), `"openWalk"`)
}
