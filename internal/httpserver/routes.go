package httpserver

import (
	"net/http"
	"time"

	"github.com/archer-developer/miranda-baby-terminal/internal/i18n"
	"github.com/archer-developer/miranda-baby-terminal/internal/journal"
)

// cookieValue reads a request cookie, empty when absent.
func cookieValue(r *http.Request, name string) string {
	c, err := r.Cookie(name)
	if err != nil {
		return ""
	}
	return c.Value
}

// Data routes (spec §3.2). Every handler binds identity server-side:
// userId is the introspected session username, subjectId the resolved
// configured child — the browser sets neither (S-21). State-changing
// feeding/sleep routes map INVALID_* to 409 STATE_CONFLICT (S-7).

func (s *Server) registerDataRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/state", s.requireSession(s.handleState))
	mux.HandleFunc("GET /api/days", s.requireSession(s.handleDays))
	mux.HandleFunc("GET /api/medcard", s.requireSession(s.handleMedcard))
	mux.HandleFunc("POST /api/feedings/start", s.requireSession(s.markOrigin("feeding", s.handleFeedingStart)))
	mux.HandleFunc("POST /api/feedings/finish", s.requireSession(s.markOrigin("feeding", s.handleFeedingFinish)))
	mux.HandleFunc("POST /api/feedings", s.requireSession(s.markOrigin("feeding", s.handleFeedingInstant)))
	mux.HandleFunc("POST /api/diapers", s.requireSession(s.markOrigin("diaper", s.handleDiaper)))
	mux.HandleFunc("POST /api/sleeps/start", s.requireSession(s.markOrigin("sleep", s.handleSleepStart)))
	mux.HandleFunc("POST /api/sleeps/finish", s.requireSession(s.markOrigin("sleep", s.handleSleepFinish)))
	mux.HandleFunc("POST /api/walks/start", s.requireSession(s.markOrigin("walk", s.handleWalkStart)))
	mux.HandleFunc("POST /api/walks/finish", s.requireSession(s.markOrigin("walk", s.handleWalkFinish)))
	mux.HandleFunc("DELETE /api/entries/{kind}/{id}", s.requireSession(s.handleDeleteEntry))
	mux.HandleFunc("POST /api/client-log", s.requireSession(s.handleClientLog))
}

// childAndUser resolves the child and returns the session username; on
// failure it has already written the response.
func (s *Server) childAndUser(w http.ResponseWriter, r *http.Request) (string, string, bool) {
	sess, _ := sessionFromCtx(r.Context())
	child, apiErr := s.resolveChild(r)
	if apiErr != nil {
		writeError(w, apiErr.status, apiErr.code, apiErr.message)
		return "", "", false
	}
	return sess.User.Username, child.ID, true
}

func (s *Server) handleState(w http.ResponseWriter, r *http.Request) {
	sess, _ := sessionFromCtx(r.Context())
	child, apiErr := s.resolveChild(r)
	if apiErr != nil {
		writeError(w, apiErr.status, apiErr.code, apiErr.message)
		return
	}

	state, err := journal.FetchState(r.Context(), s.card, sess.User.Username, child, time.Now())
	if err != nil {
		writeCardError(w, err, false)
		return
	}
	writeJSON(w, http.StatusOK, state)
}

func (s *Server) handleDays(w http.ResponseWriter, r *http.Request) {
	sess, _ := sessionFromCtx(r.Context())
	child, apiErr := s.resolveChild(r)
	if apiErr != nil {
		writeError(w, apiErr.status, apiErr.code, apiErr.message)
		return
	}

	// ?date=YYYY-MM-DD selects the newer day of the pair (date/date-1);
	// omitted means today/yesterday. The date is the child's local calendar
	// day; future days have no data and are rejected.
	now := time.Now()
	var anchor time.Time
	if d := r.URL.Query().Get("date"); d != "" {
		loc, err := time.LoadLocation(child.Timezone)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "INTERNAL", "bad child timezone")
			return
		}
		parsed, err := time.ParseInLocation("2006-01-02", d, loc)
		if err != nil {
			writeError(w, http.StatusBadRequest, "BAD_REQUEST", "date must be YYYY-MM-DD")
			return
		}
		local := now.In(loc)
		todayStart := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, loc)
		if parsed.After(todayStart) {
			writeError(w, http.StatusBadRequest, "BAD_REQUEST", "date must not be in the future")
			return
		}
		anchor = parsed
	}

	// Entry summaries are localized server-side from the shared catalog;
	// the language is the device cookie, else Accept-Language, else ru.
	lang := i18n.Resolve(cookieValue(r, i18n.LangCookie), r.Header.Get("Accept-Language"))
	days, err := journal.FetchDays(r.Context(), s.card, sess.User.Username, child, now, anchor, i18n.Strings(lang))
	if err != nil {
		writeCardError(w, err, false)
		return
	}
	writeJSON(w, http.StatusOK, days)
}

func (s *Server) handleFeedingStart(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Type        string `json:"type"`
		BreastSide  string `json:"breastSide"`
		OfferedMl   *int   `json:"offeredMl"`
		FormulaName string `json:"formulaName"`
		StartedAt   string `json:"startedAt"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	// Only timed types start a timer; water and solids are instant logs
	// through POST /api/feedings (spec §5.2).
	switch in.Type {
	case "breast", "expressed_milk", "formula":
	default:
		writeError(w, http.StatusBadRequest, "BAD_REQUEST", "type must be breast, expressed_milk or formula")
		return
	}
	user, child, ok := s.childAndUser(w, r)
	if !ok {
		return
	}

	entry := map[string]any{"type": in.Type}
	if in.BreastSide != "" {
		entry["breastSide"] = in.BreastSide
	}
	if in.OfferedMl != nil {
		entry["offeredMl"] = *in.OfferedMl
	}
	if in.FormulaName != "" {
		entry["formulaName"] = in.FormulaName
	}
	if in.StartedAt != "" {
		entry["startedAt"] = in.StartedAt
	}
	// No endedAt and no quantities: the feeding is open until finish (S-24).

	s.writeFeedingResult(w, r, user, child, entry, true)
}

func (s *Server) handleFeedingFinish(w http.ResponseWriter, r *http.Request) {
	var in struct {
		FeedingID    string `json:"feedingId"`
		EndedAt      string `json:"endedAt"`
		BreastSide   string `json:"breastSide"`
		LeftMinutes  *int   `json:"leftMinutes"`
		RightMinutes *int   `json:"rightMinutes"`
		EatenMl      *int   `json:"eatenMl"`
		OfferedMl    *int   `json:"offeredMl"`
		FormulaName  string `json:"formulaName"`
		Note         string `json:"note"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	if in.FeedingID == "" {
		writeError(w, http.StatusBadRequest, "BAD_REQUEST", "feedingId is required")
		return
	}
	user, child, ok := s.childAndUser(w, r)
	if !ok {
		return
	}

	patch := map[string]any{"feedingId": in.FeedingID}
	if in.EndedAt != "" {
		patch["endedAt"] = in.EndedAt
	}
	if in.BreastSide != "" {
		patch["breastSide"] = in.BreastSide
	}
	if in.LeftMinutes != nil {
		patch["leftMinutes"] = *in.LeftMinutes
	}
	if in.RightMinutes != nil {
		patch["rightMinutes"] = *in.RightMinutes
	}
	if in.EatenMl != nil {
		patch["eatenMl"] = *in.EatenMl
	}
	if in.OfferedMl != nil {
		patch["offeredMl"] = *in.OfferedMl
	}
	if in.FormulaName != "" {
		patch["formulaName"] = in.FormulaName
	}
	if in.Note != "" {
		patch["note"] = in.Note
	}

	f, err := journal.FinishFeeding(r.Context(), s.card, user, child, patch)
	if err != nil {
		writeCardError(w, err, true)
		return
	}
	s.writeFeedingView(w, r, f)
}

func (s *Server) handleFeedingInstant(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Type         string         `json:"type"`
		StartedAt    string         `json:"startedAt"`
		EndedAt      string         `json:"endedAt"`
		BreastSide   string         `json:"breastSide"`
		LeftMinutes  *int           `json:"leftMinutes"`
		RightMinutes *int           `json:"rightMinutes"`
		EatenMl      *int           `json:"eatenMl"`
		OfferedMl    *int           `json:"offeredMl"`
		FormulaName  string         `json:"formulaName"`
		Foods        []journal.Food `json:"foods"`
		Note         string         `json:"note"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	switch in.Type {
	case "breast", "expressed_milk", "formula", "water", "solids":
	default:
		writeError(w, http.StatusBadRequest, "BAD_REQUEST", "unknown feeding type")
		return
	}
	user, child, ok := s.childAndUser(w, r)
	if !ok {
		return
	}

	entry := map[string]any{"type": in.Type}
	if in.StartedAt != "" {
		entry["startedAt"] = in.StartedAt
	}
	if in.EndedAt != "" {
		entry["endedAt"] = in.EndedAt
	}
	if in.BreastSide != "" {
		entry["breastSide"] = in.BreastSide
	}
	if in.LeftMinutes != nil {
		entry["leftMinutes"] = *in.LeftMinutes
	}
	if in.RightMinutes != nil {
		entry["rightMinutes"] = *in.RightMinutes
	}
	if in.EatenMl != nil {
		entry["eatenMl"] = *in.EatenMl
	}
	if in.OfferedMl != nil {
		entry["offeredMl"] = *in.OfferedMl
	}
	if in.FormulaName != "" {
		entry["formulaName"] = in.FormulaName
	}
	if len(in.Foods) > 0 {
		entry["foods"] = in.Foods
	}
	if in.Note != "" {
		entry["note"] = in.Note
	}

	s.writeFeedingResult(w, r, user, child, entry, true)
}

// writeFeedingResult logs one feeding entry and answers {feeding}.
func (s *Server) writeFeedingResult(w http.ResponseWriter, r *http.Request, user, child string, entry map[string]any, stateRoute bool) {
	f, err := journal.LogFeeding(r.Context(), s.card, user, child, entry)
	if err != nil {
		writeCardError(w, err, stateRoute)
		return
	}
	s.writeFeedingView(w, r, f)
}

func (s *Server) writeFeedingView(w http.ResponseWriter, r *http.Request, f journal.Feeding) {
	child, apiErr := s.resolveChild(r)
	if apiErr != nil {
		writeError(w, apiErr.status, apiErr.code, apiErr.message)
		return
	}
	loc, err := time.LoadLocation(child.Timezone)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "INTERNAL", "bad child timezone")
		return
	}
	view, err := f.View(loc)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "INTERNAL", "bad card timestamp")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"feeding": view})
}

func (s *Server) handleDiaper(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Type             string `json:"type"`
		ChangedAt        string `json:"changedAt"`
		StoolColor       string `json:"stoolColor"`
		StoolConsistency string `json:"stoolConsistency"`
		Note             string `json:"note"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	switch in.Type {
	case "wet", "dirty", "mixed", "dry":
	default:
		writeError(w, http.StatusBadRequest, "BAD_REQUEST", "type must be wet, dirty, mixed or dry")
		return
	}
	user, child, ok := s.childAndUser(w, r)
	if !ok {
		return
	}

	entry := map[string]any{"type": in.Type}
	if in.ChangedAt != "" {
		entry["changedAt"] = in.ChangedAt
	}
	if in.StoolColor != "" {
		entry["stoolColor"] = in.StoolColor
	}
	if in.StoolConsistency != "" {
		entry["stoolConsistency"] = in.StoolConsistency
	}
	if in.Note != "" {
		entry["note"] = in.Note
	}

	d, err := journal.LogDiaper(r.Context(), s.card, user, child, entry)
	if err != nil {
		// Diaper logs are input routes: INVALID_* stays 422 (spec §3.2).
		writeCardError(w, err, false)
		return
	}
	loc, apiErr := s.childLocation(r)
	if apiErr != nil {
		writeError(w, apiErr.status, apiErr.code, apiErr.message)
		return
	}
	view, err := d.View(loc)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "INTERNAL", "bad card timestamp")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"diaper": view})
}

func (s *Server) handleSleepStart(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Type      string `json:"type"`
		Place     string `json:"place"`
		StartedAt string `json:"startedAt"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	if in.Type == "" {
		in.Type = "auto" // the card resolves nap/night by local start time
	}
	switch in.Type {
	case "nap", "night", "auto":
	default:
		writeError(w, http.StatusBadRequest, "BAD_REQUEST", "type must be nap, night or auto")
		return
	}
	user, child, ok := s.childAndUser(w, r)
	if !ok {
		return
	}

	entry := map[string]any{"type": in.Type}
	if in.Place != "" {
		entry["place"] = in.Place
	}
	if in.StartedAt != "" {
		entry["startedAt"] = in.StartedAt
	}
	// No endedAt: the sleep is open until finish_sleep (S-28).

	sl, err := journal.LogSleep(r.Context(), s.card, user, child, entry)
	if err != nil {
		writeCardError(w, err, true)
		return
	}
	s.writeSleepView(w, r, sl)
}

func (s *Server) handleSleepFinish(w http.ResponseWriter, r *http.Request) {
	var in struct {
		EndedAt string `json:"endedAt"`
		Wakeups *int   `json:"wakeups"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	user, child, ok := s.childAndUser(w, r)
	if !ok {
		return
	}

	patch := map[string]any{}
	if in.EndedAt != "" {
		patch["endedAt"] = in.EndedAt
	}
	if in.Wakeups != nil {
		patch["wakeups"] = *in.Wakeups
	}

	sl, err := journal.FinishSleep(r.Context(), s.card, user, child, patch)
	if err != nil {
		writeCardError(w, err, true)
		return
	}
	s.writeSleepView(w, r, sl)
}

func (s *Server) writeSleepView(w http.ResponseWriter, r *http.Request, sl journal.Sleep) {
	loc, apiErr := s.childLocation(r)
	if apiErr != nil {
		writeError(w, apiErr.status, apiErr.code, apiErr.message)
		return
	}
	view, err := sl.View(loc)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "INTERNAL", "bad card timestamp")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"sleep": view})
}

func (s *Server) handleWalkStart(w http.ResponseWriter, r *http.Request) {
	var in struct {
		StartedAt string `json:"startedAt"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	user, child, ok := s.childAndUser(w, r)
	if !ok {
		return
	}

	entry := map[string]any{}
	if in.StartedAt != "" {
		entry["startedAt"] = in.StartedAt
	}
	// No endedAt: the walk is open until finish_walk.

	wlk, err := journal.LogWalk(r.Context(), s.card, user, child, entry)
	if err != nil {
		writeCardError(w, err, true)
		return
	}
	s.writeWalkView(w, r, wlk)
}

func (s *Server) handleWalkFinish(w http.ResponseWriter, r *http.Request) {
	var in struct {
		EndedAt string `json:"endedAt"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	user, child, ok := s.childAndUser(w, r)
	if !ok {
		return
	}

	patch := map[string]any{}
	if in.EndedAt != "" {
		patch["endedAt"] = in.EndedAt
	}

	wlk, err := journal.FinishWalk(r.Context(), s.card, user, child, patch)
	if err != nil {
		writeCardError(w, err, true)
		return
	}
	s.writeWalkView(w, r, wlk)
}

func (s *Server) writeWalkView(w http.ResponseWriter, r *http.Request, wlk journal.Walk) {
	loc, apiErr := s.childLocation(r)
	if apiErr != nil {
		writeError(w, apiErr.status, apiErr.code, apiErr.message)
		return
	}
	view, err := wlk.View(loc)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "INTERNAL", "bad card timestamp")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"walk": view})
}

func (s *Server) handleDeleteEntry(w http.ResponseWriter, r *http.Request) {
	kind := r.PathValue("kind")
	switch kind {
	case "feeding", "diaper", "sleep", "walk":
	default:
		writeError(w, http.StatusBadRequest, "BAD_REQUEST", "kind must be feeding, diaper, sleep or walk")
		return
	}
	sess, _ := sessionFromCtx(r.Context())

	deleted, err := journal.DeleteEntry(r.Context(), s.card, sess.User.Username, kind, r.PathValue("id"))
	if err != nil {
		writeCardError(w, err, false)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"deleted": deleted})
}

// clientLogEventsCap bounds one batch (spec S-11).
const clientLogEventsCap = 50

func (s *Server) handleClientLog(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Events []struct {
			TS      string         `json:"ts"`
			Screen  string         `json:"screen"`
			Action  string         `json:"action"`
			Child   string         `json:"child"`
			Details map[string]any `json:"details"`
		} `json:"events"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	if len(in.Events) > clientLogEventsCap {
		writeError(w, http.StatusBadRequest, "BAD_REQUEST", "too many events (max 50)")
		return
	}
	sess, _ := sessionFromCtx(r.Context())
	for _, e := range in.Events {
		s.logger.Info("client", "source", "client", "user", sess.User.Username,
			"ts", e.TS, "screen", e.Screen, "action", e.Action, "child", e.Child, "details", e.Details)
	}
	w.WriteHeader(http.StatusNoContent)
}

// childLocation loads the resolved child's timezone (validated at config
// load, so a LoadLocation error here is a bug, not user input).
func (s *Server) childLocation(r *http.Request) (*time.Location, *apiError) {
	child, apiErr := s.resolveChild(r)
	if apiErr != nil {
		return nil, apiErr
	}
	loc, err := time.LoadLocation(child.Timezone)
	if err != nil {
		return nil, &apiError{status: http.StatusInternalServerError, code: "INTERNAL", message: "bad child timezone"}
	}
	return loc, nil
}
