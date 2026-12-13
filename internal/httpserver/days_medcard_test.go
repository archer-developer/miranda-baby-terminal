package httpserver

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func minskNow(t *testing.T) time.Time {
	t.Helper()
	loc, err := time.LoadLocation("Europe/Minsk")
	require.NoError(t, err)
	return time.Now().In(loc)
}

func TestDays_ShapeAndWindows(t *testing.T) {
	env := newTestEnv(t, kidChildren())
	now := minskNow(t)
	day := func(offset int) string { return now.AddDate(0, 0, offset).Format("2006-01-02") }

	env.card.lists["medical.list_feedings"] = []any{
		map[string]any{"feedingId": "f1", "type": "water", "startedAt": day(0) + " 00:10", "endedAt": day(0) + " 00:10", "eatenMl": 30},
	}
	env.card.lists["medical.list_sleeps"] = []any{
		map[string]any{"sleepId": "s1", "type": "night", "startedAt": day(-1) + " 21:00", "endedAt": day(-1) + " 23:00"},
	}

	rec := doJSON(t, env.handler, http.MethodGet, "/api/days?child=kid", "", authCookie())
	require.Equal(t, http.StatusOK, rec.Code)

	var days struct {
		Today struct {
			Date     string `json:"date"`
			Feedings struct {
				Count int            `json:"count"`
				Ml    map[string]int `json:"ml"`
			} `json:"feedings"`
			Sleep struct {
				TotalMinutes int `json:"totalMinutes"`
			} `json:"sleep"`
			Entries []struct {
				Kind    string `json:"kind"`
				Summary string `json:"summary"`
			} `json:"entries"`
		} `json:"today"`
		Yesterday struct {
			Date  string `json:"date"`
			Sleep struct {
				TotalMinutes int `json:"totalMinutes"`
				Count        int `json:"count"`
			} `json:"sleep"`
		} `json:"yesterday"`
		GeneratedAt string `json:"generatedAt"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &days))

	assert.Equal(t, day(0), days.Today.Date)
	assert.Equal(t, day(-1), days.Yesterday.Date)
	assert.Equal(t, 1, days.Today.Feedings.Count)
	assert.Equal(t, 30, days.Today.Feedings.Ml["water"])
	assert.Equal(t, 120, days.Yesterday.Sleep.TotalMinutes)
	assert.Equal(t, 1, days.Yesterday.Sleep.Count)
	assert.Zero(t, days.Today.Sleep.TotalMinutes)
	assert.NotEmpty(t, days.GeneratedAt)
	require.Len(t, days.Today.Entries, 1)
	assert.Equal(t, "feeding", days.Today.Entries[0].Kind)

	calls := env.card.callsFor("medical.list_sleeps")
	require.Len(t, calls, 1)
	assert.Equal(t, day(-2), calls[0].args["from"], "S-34: sleeps fetched from yesterday-1")
	assert.Equal(t, "alice", calls[0].args["userId"])
	assert.Equal(t, "kid", calls[0].args["subjectId"])
}

func TestDays_RequiresSession(t *testing.T) {
	env := newTestEnv(t, kidChildren())
	rec := doJSON(t, env.handler, http.MethodGet, "/api/days?child=kid", "")
	assert.Equal(t, http.StatusUnauthorized, rec.Code)
}

func TestDays_SummaryLanguageFromCookie(t *testing.T) {
	env := newTestEnv(t, kidChildren())
	now := minskNow(t)
	env.card.lists["medical.list_feedings"] = []any{
		map[string]any{"feedingId": "f1", "type": "breast", "breastSide": "left",
			"startedAt": now.Format("2006-01-02") + " 00:20", "endedAt": now.Format("2006-01-02") + " 00:40", "leftMinutes": 15},
	}
	langCookie := &http.Cookie{Name: "baby_terminal_lang", Value: "en"}

	rec := doJSON(t, env.handler, http.MethodGet, "/api/days?child=kid", "", authCookie(), langCookie)
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Body.String(), "Breast (left) · 15 min")

	rec = doJSON(t, env.handler, http.MethodGet, "/api/days?child=kid", "", authCookie())
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Body.String(), "Грудь (левая) · 15 мин", "no cookie and no Accept-Language falls back to ru (S-68)")
}

func TestMedcard_SectionsAndArgs(t *testing.T) {
	env := newTestEnv(t, kidChildren())
	env.card.lists["medical.list_vital_signs"] = []any{
		map[string]any{"vitalSignId": "v1", "type": "weight", "value": 3.52, "unit": "kg", "measuredAt": "2026-12-01"},
		map[string]any{"vitalSignId": "v2", "type": "height", "value": 52, "unit": "cm", "measuredAt": "2026-12-01"},
	}

	rec := doJSON(t, env.handler, http.MethodGet, "/api/medcard?child=kid", "", authCookie())
	require.Equal(t, http.StatusOK, rec.Code)

	var body struct {
		Profile        json.RawMessage `json:"profile"`
		PlannedActions json.RawMessage `json:"plannedActions"`
		VitalSigns     struct {
			Weight struct {
				Entries []struct {
					VitalSignID string `json:"vitalSignId"`
				} `json:"entries"`
			} `json:"weight"`
			Height struct {
				Entries []struct {
					VitalSignID string `json:"vitalSignId"`
				} `json:"entries"`
			} `json:"height"`
		} `json:"vitalSigns"`
		Errors      map[string]any `json:"errors"`
		GeneratedAt string         `json:"generatedAt"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	assert.NotEmpty(t, body.Profile)
	assert.NotEmpty(t, body.PlannedActions)
	require.Len(t, body.VitalSigns.Weight.Entries, 1)
	assert.Equal(t, "v1", body.VitalSigns.Weight.Entries[0].VitalSignID)
	require.Len(t, body.VitalSigns.Height.Entries, 1)
	assert.Equal(t, "v2", body.VitalSigns.Height.Entries[0].VitalSignID)
	assert.Empty(t, body.Errors)
	assert.NotEmpty(t, body.GeneratedAt)

	profileCalls := env.card.callsFor("medical.profile")
	require.Len(t, profileCalls, 1)
	assert.Equal(t, "json", profileCalls[0].args["format"])
	assert.Equal(t, "alice", profileCalls[0].args["userId"])
	assert.Equal(t, "kid", profileCalls[0].args["subjectId"])

	plannedCalls := env.card.callsFor("medical.planned_actions")
	require.Len(t, plannedCalls, 1)
	assert.Equal(t, false, plannedCalls[0].args["includeResolved"])

	vitalCalls := env.card.callsFor("medical.list_vital_signs")
	require.Len(t, vitalCalls, 2)
	types := map[string]bool{}
	for _, c := range vitalCalls {
		types[c.args["type"].(string)] = true
		assert.Equal(t, float64(100), c.args["limit"])
	}
	assert.True(t, types["weight"])
	assert.True(t, types["height"])
}

func TestMedcard_PerSectionError(t *testing.T) {
	env := newTestEnv(t, kidChildren())
	env.card.errCode["medical.planned_actions"] = "STORAGE_ERROR"

	rec := doJSON(t, env.handler, http.MethodGet, "/api/medcard?child=kid", "", authCookie())
	require.Equal(t, http.StatusOK, rec.Code, "one failed section must not sink the others (S-9)")

	var body struct {
		Profile        json.RawMessage `json:"profile"`
		PlannedActions json.RawMessage `json:"plannedActions"`
		Errors         map[string]struct {
			Code string `json:"code"`
		} `json:"errors"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	assert.NotEmpty(t, body.Profile)
	assert.Equal(t, "null", string(body.PlannedActions), "a failed section is null, not half-decoded")
	require.Contains(t, body.Errors, "plannedActions")
	assert.Equal(t, "STORAGE_ERROR", body.Errors["plannedActions"].Code)
}

func TestMedcard_VitalSignsPartialError(t *testing.T) {
	env := newTestEnv(t, kidChildren())
	env.card.errCode["medical.list_vital_signs"] = "STORAGE_ERROR"

	rec := doJSON(t, env.handler, http.MethodGet, "/api/medcard?child=kid", "", authCookie())
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Body.String(), `"vitalSigns":{"code":"STORAGE_ERROR"`)
	assert.Contains(t, rec.Body.String(), `"weight":null`)
	assert.Contains(t, rec.Body.String(), `"height":null`)
}

func TestMedcard_UserNotFound_403(t *testing.T) {
	env := newTestEnv(t, kidChildren())
	env.card.errCode["medical.profile"] = "USER_NOT_FOUND"

	rec := doJSON(t, env.handler, http.MethodGet, "/api/medcard?child=kid", "", authCookie())
	assert.Equal(t, http.StatusForbidden, rec.Code)
	assert.Equal(t, "NO_ACCESS", errorCode(t, rec))
}

func TestMedcard_CardDown_502(t *testing.T) {
	env := newTestEnv(t, kidChildren())
	env.cardSrv.Close()

	rec := doJSON(t, env.handler, http.MethodGet, "/api/medcard?child=kid", "", authCookie())
	assert.Equal(t, http.StatusBadGateway, rec.Code)
	assert.Equal(t, "UPSTREAM_UNAVAILABLE", errorCode(t, rec))
}

func TestDays_DateParamShiftsPairAndWindows(t *testing.T) {
	env := newTestEnv(t, kidChildren())
	anchor := minskNow(t).AddDate(0, 0, -5)
	day := func(offset int) string { return anchor.AddDate(0, 0, offset).Format("2006-01-02") }
	env.card.lists["medical.list_sleeps"] = []any{
		map[string]any{"sleepId": "s1", "type": "night", "startedAt": day(-1) + " 22:00", "endedAt": day(0) + " 01:00"},
	}

	rec := doJSON(t, env.handler, http.MethodGet, "/api/days?child=kid&date="+day(0), "", authCookie())
	require.Equal(t, http.StatusOK, rec.Code)

	var days struct {
		Today struct {
			Date         string `json:"date"`
			AwakeMinutes int    `json:"awakeMinutes"`
			Sleep        struct {
				TotalMinutes int `json:"totalMinutes"`
			} `json:"sleep"`
		} `json:"today"`
		Yesterday struct {
			Date  string `json:"date"`
			Sleep struct {
				TotalMinutes int `json:"totalMinutes"`
			} `json:"sleep"`
		} `json:"yesterday"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &days))
	assert.Equal(t, day(0), days.Today.Date)
	assert.Equal(t, day(-1), days.Yesterday.Date)
	assert.Equal(t, 120, days.Yesterday.Sleep.TotalMinutes)
	assert.Equal(t, 60, days.Today.Sleep.TotalMinutes)
	assert.Equal(t, 1440-60, days.Today.AwakeMinutes, "a past newer day is a full day, not up to now")

	calls := env.card.callsFor("medical.list_sleeps")
	require.Len(t, calls, 1)
	assert.Equal(t, day(-2), calls[0].args["from"])
	assert.Equal(t, day(0), calls[0].args["to"])
}

func TestDays_DateParamValidation(t *testing.T) {
	env := newTestEnv(t, kidChildren())
	tomorrow := minskNow(t).AddDate(0, 0, 1).Format("2006-01-02")
	for _, q := range []string{"date=2026-13-99", "date=tomorrow", "date=" + tomorrow} {
		rec := doJSON(t, env.handler, http.MethodGet, "/api/days?child=kid&"+q, "", authCookie())
		assert.Equal(t, http.StatusBadRequest, rec.Code, q)
		assert.Equal(t, "BAD_REQUEST", errorCode(t, rec), q)
	}
}
