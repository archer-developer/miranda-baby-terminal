package httpserver

import (
	"encoding/json"
	"errors"
	"net/http"
	"sync"
	"time"

	"github.com/archer-developer/miranda-baby-terminal/internal/mcpclient"
)

// GET /api/medcard (spec §5.6, P5): the read-only medical-card screen.
// Three sections are fetched in parallel — profile (all sections, json),
// planned actions (pending only) and vital signs (weight and height
// history) — and each failure is reported in errors[section] while the
// successful sections still render. Content passes through in the card's
// own format (C2); the UI localizes labels, never medical content.
//
// Access is uniform per child, so USER_NOT_FOUND on any section is the
// spec §3.2 403 NO_ACCESS for the whole route. When every section failed
// because the card is unreachable, the answer is 502 UPSTREAM_UNAVAILABLE
// (the §7.5 banner) rather than an empty 200.

// medcardVitalsLimit is the §5.6 history depth per vital-sign type.
const medcardVitalsLimit = 100

type medcardSection struct {
	data json.RawMessage
	err  error
}

func (s *Server) handleMedcard(w http.ResponseWriter, r *http.Request) {
	user, child, ok := s.childAndUser(w, r)
	if !ok {
		return
	}

	var profile, planned, weight, height medcardSection
	var wg sync.WaitGroup
	fetch := func(sec *medcardSection, tool string, args map[string]any) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			args["userId"] = user
			args["subjectId"] = child
			sec.err = s.card.Call(r.Context(), tool, args, &sec.data)
		}()
	}
	fetch(&profile, "medical.profile", map[string]any{"format": "json"})
	fetch(&planned, "medical.planned_actions", map[string]any{"includeResolved": false})
	fetch(&weight, "medical.list_vital_signs", map[string]any{"type": "weight", "limit": medcardVitalsLimit})
	fetch(&height, "medical.list_vital_signs", map[string]any{"type": "height", "limit": medcardVitalsLimit})
	wg.Wait()

	sections := []struct {
		name string
		sec  *medcardSection
	}{
		{"profile", &profile},
		{"plannedActions", &planned},
		{"vitalSigns", &weight},
		{"vitalSigns", &height},
	}
	for _, item := range sections {
		var cardErr *mcpclient.CardError
		if errors.As(item.sec.err, &cardErr) && cardErr.Code == "USER_NOT_FOUND" {
			writeError(w, http.StatusForbidden, "NO_ACCESS", "no access")
			return
		}
	}
	allUpstream := true
	for _, item := range sections {
		if item.sec.err == nil || !errors.Is(item.sec.err, mcpclient.ErrUpstream) {
			allUpstream = false
			break
		}
	}
	if allUpstream {
		writeError(w, http.StatusBadGateway, "UPSTREAM_UNAVAILABLE", "medical card is unavailable")
		return
	}

	errs := map[string]any{}
	addErr := func(name string, err error) {
		if err == nil {
			return
		}
		if _, seen := errs[name]; seen {
			return // one entry per section; the first failure wins
		}
		var cardErr *mcpclient.CardError
		switch {
		case errors.As(err, &cardErr):
			errs[name] = map[string]string{"code": cardErr.Code, "message": cardErr.Message}
		case errors.Is(err, mcpclient.ErrUpstream):
			errs[name] = map[string]string{"code": "UPSTREAM_UNAVAILABLE", "message": "medical card is unavailable"}
		default:
			errs[name] = map[string]string{"code": "INTERNAL", "message": "internal error"}
		}
	}
	addErr("profile", profile.err)
	addErr("plannedActions", planned.err)
	addErr("vitalSigns", weight.err)
	addErr("vitalSigns", height.err)

	loc, apiErr := s.childLocation(r)
	if apiErr != nil {
		writeError(w, apiErr.status, apiErr.code, apiErr.message)
		return
	}

	body := map[string]any{
		"profile":        rawOrNull(profile.data),
		"plannedActions": rawOrNull(planned.data),
		"vitalSigns": map[string]any{
			"weight": rawOrNull(weight.data),
			"height": rawOrNull(height.data),
		},
		"generatedAt": time.Now().In(loc).Format(time.RFC3339),
	}
	if len(errs) > 0 {
		body["errors"] = errs
	}
	writeJSON(w, http.StatusOK, body)
}

// rawOrNull keeps a failed section null instead of a half-decoded value.
func rawOrNull(data json.RawMessage) any {
	if len(data) == 0 {
		return nil
	}
	return data
}
