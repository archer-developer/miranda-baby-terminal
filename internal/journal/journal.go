// Package journal is the terminal's domain layer over the medical card's
// journal tools (spec §3.4, §4.4, §5.2–5.3): typed card entries, the
// card-local ↔ browser-RFC3339 time conversion, and the deterministic
// open-entity/state computation. No LLM, no storage — every fact comes
// from the card (C3, C9).
//
// The card answers times as subject-local "2006-01-02 15:04" strings; the
// browser gets RFC 3339 with offset in the child's timezone (spec §3.2).
// Inputs from the browser are RFC 3339 and pass through to the card
// unchanged — the card accepts both forms.
package journal

import (
	"context"
	"fmt"
	"time"
)

// CardClient is the MCP surface this package needs (internal/mcpclient
// satisfies it).
type CardClient interface {
	Call(ctx context.Context, tool string, args any, out any) error
}

// cardTimeLayout is the card's subject-local output format (minute precision).
const cardTimeLayout = "2006-01-02 15:04"

// Feeding is one card feeding entry (docs/mcp/11-journals.md §8). Optional
// quantities are pointers: an absent eatenMl is not the same as 0 ("didn't
// drink"), which matters for the open-feeding definition (§4.4).
type Feeding struct {
	FeedingID    string `json:"feedingId"`
	Type         string `json:"type"`
	StartedAt    string `json:"startedAt"`
	EndedAt      string `json:"endedAt,omitempty"`
	BreastSide   string `json:"breastSide,omitempty"`
	LeftMinutes  *int   `json:"leftMinutes,omitempty"`
	RightMinutes *int   `json:"rightMinutes,omitempty"`
	EatenMl      *int   `json:"eatenMl,omitempty"`
	OfferedMl    *int   `json:"offeredMl,omitempty"`
	FormulaName  string `json:"formulaName,omitempty"`
	Foods        []Food `json:"foods,omitempty"`
	Note         string `json:"note,omitempty"`
	LoggedBy     string `json:"loggedBy,omitempty"`
	Duplicate    bool   `json:"duplicate,omitempty"`
}

// Food is one solids item.
type Food struct {
	Food      string `json:"food"`
	EatenG    *int   `json:"eatenG,omitempty"`
	FirstTime bool   `json:"firstTime,omitempty"`
}

// Diaper is one card diaper entry (§12).
type Diaper struct {
	DiaperID         string `json:"diaperId"`
	Type             string `json:"type"`
	ChangedAt        string `json:"changedAt"`
	StoolColor       string `json:"stoolColor,omitempty"`
	StoolConsistency string `json:"stoolConsistency,omitempty"`
	Note             string `json:"note,omitempty"`
	LoggedBy         string `json:"loggedBy,omitempty"`
	Duplicate        bool   `json:"duplicate,omitempty"`
}

// Sleep is one card sleep entry (§15). Open marks a sleep with no end.
type Sleep struct {
	SleepID         string `json:"sleepId"`
	Type            string `json:"type"`
	StartedAt       string `json:"startedAt"`
	EndedAt         string `json:"endedAt,omitempty"`
	DurationMinutes *int   `json:"durationMinutes,omitempty"`
	Place           string `json:"place,omitempty"`
	Wakeups         *int   `json:"wakeups,omitempty"`
	Note            string `json:"note,omitempty"`
	Open            bool   `json:"open,omitempty"`
	LoggedBy        string `json:"loggedBy,omitempty"`
	Duplicate       bool   `json:"duplicate,omitempty"`
	Finished        bool   `json:"finished,omitempty"`
}

// Walk is one card walk entry (card journal_walk): a start and optional end,
// no extra fields.
type Walk struct {
	WalkID          string `json:"walkId"`
	StartedAt       string `json:"startedAt"`
	EndedAt         string `json:"endedAt,omitempty"`
	DurationMinutes *int   `json:"durationMinutes,omitempty"`
	Open            bool   `json:"open,omitempty"`
	LoggedBy        string `json:"loggedBy,omitempty"`
	Duplicate       bool   `json:"duplicate,omitempty"`
	Finished        bool   `json:"finished,omitempty"`
}

// ParseCardTime parses a card timestamp (subject-local minute precision, or
// RFC 3339) in the child's location.
func ParseCardTime(s string, loc *time.Location) (time.Time, error) {
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t.In(loc), nil
	}
	t, err := time.ParseInLocation(cardTimeLayout, s, loc)
	if err != nil {
		return time.Time{}, fmt.Errorf("journal: parse card time %q: %w", s, err)
	}
	return t, nil
}

// FormatBrowser renders a time as RFC 3339 with offset in the child's zone.
func FormatBrowser(t time.Time, loc *time.Location) string {
	return t.In(loc).Format(time.RFC3339)
}

// FeedingView is a feeding for the browser: card fields with RFC 3339 times.
type FeedingView struct {
	FeedingID    string `json:"feedingId"`
	Type         string `json:"type"`
	StartedAt    string `json:"startedAt"`
	EndedAt      string `json:"endedAt,omitempty"`
	BreastSide   string `json:"breastSide,omitempty"`
	LeftMinutes  *int   `json:"leftMinutes,omitempty"`
	RightMinutes *int   `json:"rightMinutes,omitempty"`
	EatenMl      *int   `json:"eatenMl,omitempty"`
	OfferedMl    *int   `json:"offeredMl,omitempty"`
	FormulaName  string `json:"formulaName,omitempty"`
	Foods        []Food `json:"foods,omitempty"`
	Note         string `json:"note,omitempty"`
	LoggedBy     string `json:"loggedBy,omitempty"`
}

// View converts a card feeding to its browser form.
func (f Feeding) View(loc *time.Location) (FeedingView, error) {
	started, err := ParseCardTime(f.StartedAt, loc)
	if err != nil {
		return FeedingView{}, err
	}
	view := FeedingView{
		FeedingID: f.FeedingID, Type: f.Type,
		StartedAt:  FormatBrowser(started, loc),
		BreastSide: f.BreastSide, LeftMinutes: f.LeftMinutes, RightMinutes: f.RightMinutes,
		EatenMl: f.EatenMl, OfferedMl: f.OfferedMl, FormulaName: f.FormulaName,
		Foods: f.Foods, Note: f.Note, LoggedBy: f.LoggedBy,
	}
	if f.EndedAt != "" {
		ended, err := ParseCardTime(f.EndedAt, loc)
		if err != nil {
			return FeedingView{}, err
		}
		view.EndedAt = FormatBrowser(ended, loc)
	}
	return view, nil
}

// DiaperView is a diaper for the browser.
type DiaperView struct {
	DiaperID         string `json:"diaperId"`
	Type             string `json:"type"`
	ChangedAt        string `json:"changedAt"`
	StoolColor       string `json:"stoolColor,omitempty"`
	StoolConsistency string `json:"stoolConsistency,omitempty"`
	Note             string `json:"note,omitempty"`
	LoggedBy         string `json:"loggedBy,omitempty"`
}

// View converts a card diaper to its browser form.
func (d Diaper) View(loc *time.Location) (DiaperView, error) {
	changed, err := ParseCardTime(d.ChangedAt, loc)
	if err != nil {
		return DiaperView{}, err
	}
	return DiaperView{
		DiaperID: d.DiaperID, Type: d.Type,
		ChangedAt:  FormatBrowser(changed, loc),
		StoolColor: d.StoolColor, StoolConsistency: d.StoolConsistency,
		Note: d.Note, LoggedBy: d.LoggedBy,
	}, nil
}

// SleepView is a sleep for the browser.
type SleepView struct {
	SleepID         string `json:"sleepId"`
	Type            string `json:"type"`
	StartedAt       string `json:"startedAt"`
	EndedAt         string `json:"endedAt,omitempty"`
	DurationMinutes *int   `json:"durationMinutes,omitempty"`
	Place           string `json:"place,omitempty"`
	Wakeups         *int   `json:"wakeups,omitempty"`
	Note            string `json:"note,omitempty"`
	Open            bool   `json:"open,omitempty"`
	LoggedBy        string `json:"loggedBy,omitempty"`
}

// View converts a card sleep to its browser form.
func (s Sleep) View(loc *time.Location) (SleepView, error) {
	started, err := ParseCardTime(s.StartedAt, loc)
	if err != nil {
		return SleepView{}, err
	}
	view := SleepView{
		SleepID: s.SleepID, Type: s.Type,
		StartedAt:       FormatBrowser(started, loc),
		DurationMinutes: s.DurationMinutes, Place: s.Place, Wakeups: s.Wakeups,
		Note: s.Note, Open: s.Open, LoggedBy: s.LoggedBy,
	}
	if s.EndedAt != "" {
		ended, err := ParseCardTime(s.EndedAt, loc)
		if err != nil {
			return SleepView{}, err
		}
		view.EndedAt = FormatBrowser(ended, loc)
	}
	return view, nil
}

// WalkView is a walk for the browser.
type WalkView struct {
	WalkID          string `json:"walkId"`
	StartedAt       string `json:"startedAt"`
	EndedAt         string `json:"endedAt,omitempty"`
	DurationMinutes *int   `json:"durationMinutes,omitempty"`
	Open            bool   `json:"open,omitempty"`
	LoggedBy        string `json:"loggedBy,omitempty"`
}

// View converts a card walk to its browser form.
func (w Walk) View(loc *time.Location) (WalkView, error) {
	started, err := ParseCardTime(w.StartedAt, loc)
	if err != nil {
		return WalkView{}, err
	}
	view := WalkView{
		WalkID: w.WalkID, StartedAt: FormatBrowser(started, loc),
		DurationMinutes: w.DurationMinutes, Open: w.Open, LoggedBy: w.LoggedBy,
	}
	if w.EndedAt != "" {
		ended, err := ParseCardTime(w.EndedAt, loc)
		if err != nil {
			return WalkView{}, err
		}
		view.EndedAt = FormatBrowser(ended, loc)
	}
	return view, nil
}

// --- card tool wrappers ---

type listFeedingsOutput struct {
	Entries   []Feeding `json:"entries"`
	Truncated bool      `json:"truncated"`
}

type listDiapersOutput struct {
	Entries   []Diaper `json:"entries"`
	Truncated bool     `json:"truncated"`
}

type listSleepsOutput struct {
	Entries   []Sleep `json:"entries"`
	Truncated bool    `json:"truncated"`
}

type logFeedingsOutput struct {
	Entries []Feeding `json:"entries"`
}

type logDiapersOutput struct {
	Entries []Diaper `json:"entries"`
}

type logSleepsOutput struct {
	Entries []Sleep `json:"entries"`
}

type listWalksOutput struct {
	Entries   []Walk `json:"entries"`
	Truncated bool   `json:"truncated"`
}

type logWalksOutput struct {
	Entries []Walk `json:"entries"`
}

type deleteOutput struct {
	Deleted bool `json:"deleted"`
}

// ListFeedings fetches a day window (inclusive, child-local dates), newest
// first. limit ≤ 200 per the card contract.
func ListFeedings(ctx context.Context, card CardClient, userID, subjectID, from, to string, limit int) ([]Feeding, bool, error) {
	var out listFeedingsOutput
	err := card.Call(ctx, "medical.list_feedings", map[string]any{
		"userId": userID, "subjectId": subjectID, "from": from, "to": to, "limit": limit,
	}, &out)
	return out.Entries, out.Truncated, err
}

// ListDiapers fetches a day window, newest first.
func ListDiapers(ctx context.Context, card CardClient, userID, subjectID, from, to string, limit int) ([]Diaper, bool, error) {
	var out listDiapersOutput
	err := card.Call(ctx, "medical.list_diapers", map[string]any{
		"userId": userID, "subjectId": subjectID, "from": from, "to": to, "limit": limit,
	}, &out)
	return out.Entries, out.Truncated, err
}

// ListSleeps fetches sleeps whose START falls in the window, newest first.
func ListSleeps(ctx context.Context, card CardClient, userID, subjectID, from, to string, limit int) ([]Sleep, bool, error) {
	var out listSleepsOutput
	err := card.Call(ctx, "medical.list_sleeps", map[string]any{
		"userId": userID, "subjectId": subjectID, "from": from, "to": to, "limit": limit,
	}, &out)
	return out.Entries, out.Truncated, err
}

// LogFeeding records one entry (start without endedAt, or an instant log).
func LogFeeding(ctx context.Context, card CardClient, userID, subjectID string, entry map[string]any) (Feeding, error) {
	var out logFeedingsOutput
	err := card.Call(ctx, "medical.log_feeding", map[string]any{
		"userId": userID, "subjectId": subjectID, "entries": []any{entry},
	}, &out)
	if err != nil {
		return Feeding{}, err
	}
	if len(out.Entries) != 1 {
		return Feeding{}, fmt.Errorf("journal: log_feeding returned %d entries, want 1", len(out.Entries))
	}
	return out.Entries[0], nil
}

// FinishFeeding closes an open feeding; empty feedingId lets the card pick
// the most recent open one (§21).
func FinishFeeding(ctx context.Context, card CardClient, userID, subjectID string, patch map[string]any) (Feeding, error) {
	args := map[string]any{"userId": userID, "subjectId": subjectID}
	for k, v := range patch {
		args[k] = v
	}
	var out Feeding
	err := card.Call(ctx, "medical.finish_feeding", args, &out)
	return out, err
}

// LogDiaper records one change.
func LogDiaper(ctx context.Context, card CardClient, userID, subjectID string, entry map[string]any) (Diaper, error) {
	var out logDiapersOutput
	err := card.Call(ctx, "medical.log_diaper", map[string]any{
		"userId": userID, "subjectId": subjectID, "entries": []any{entry},
	}, &out)
	if err != nil {
		return Diaper{}, err
	}
	if len(out.Entries) != 1 {
		return Diaper{}, fmt.Errorf("journal: log_diaper returned %d entries, want 1", len(out.Entries))
	}
	return out.Entries[0], nil
}

// LogSleep records one sleep (open when the entry has no endedAt).
func LogSleep(ctx context.Context, card CardClient, userID, subjectID string, entry map[string]any) (Sleep, error) {
	var out logSleepsOutput
	err := card.Call(ctx, "medical.log_sleep", map[string]any{
		"userId": userID, "subjectId": subjectID, "entries": []any{entry},
	}, &out)
	if err != nil {
		return Sleep{}, err
	}
	if len(out.Entries) != 1 {
		return Sleep{}, fmt.Errorf("journal: log_sleep returned %d entries, want 1", len(out.Entries))
	}
	return out.Entries[0], nil
}

// FinishSleep closes the child's single open sleep; it takes no id (§16).
func FinishSleep(ctx context.Context, card CardClient, userID, subjectID string, patch map[string]any) (Sleep, error) {
	args := map[string]any{"userId": userID, "subjectId": subjectID}
	for k, v := range patch {
		args[k] = v
	}
	var out Sleep
	err := card.Call(ctx, "medical.finish_sleep", args, &out)
	return out, err
}

// ListWalks fetches walks whose START falls in the window, newest first.
func ListWalks(ctx context.Context, card CardClient, userID, subjectID, from, to string, limit int) ([]Walk, bool, error) {
	var out listWalksOutput
	err := card.Call(ctx, "medical.list_walks", map[string]any{
		"userId": userID, "subjectId": subjectID, "from": from, "to": to, "limit": limit,
	}, &out)
	return out.Entries, out.Truncated, err
}

// LogWalk records one walk (open when the entry has no endedAt).
func LogWalk(ctx context.Context, card CardClient, userID, subjectID string, entry map[string]any) (Walk, error) {
	var out logWalksOutput
	err := card.Call(ctx, "medical.log_walk", map[string]any{
		"userId": userID, "subjectId": subjectID, "entries": []any{entry},
	}, &out)
	if err != nil {
		return Walk{}, err
	}
	if len(out.Entries) != 1 {
		return Walk{}, fmt.Errorf("journal: log_walk returned %d entries, want 1", len(out.Entries))
	}
	return out.Entries[0], nil
}

// FinishWalk closes the child's single open walk; it takes no id.
func FinishWalk(ctx context.Context, card CardClient, userID, subjectID string, patch map[string]any) (Walk, error) {
	args := map[string]any{"userId": userID, "subjectId": subjectID}
	for k, v := range patch {
		args[k] = v
	}
	var out Walk
	err := card.Call(ctx, "medical.finish_walk", args, &out)
	return out, err
}

// DeleteEntry removes one journal entry; kind is feeding|diaper|sleep|walk.
func DeleteEntry(ctx context.Context, card CardClient, userID, kind, id string) (bool, error) {
	var tool, idField string
	switch kind {
	case "feeding":
		tool, idField = "medical.delete_feeding", "feedingId"
	case "diaper":
		tool, idField = "medical.delete_diaper", "diaperId"
	case "sleep":
		tool, idField = "medical.delete_sleep", "sleepId"
	case "walk":
		tool, idField = "medical.delete_walk", "walkId"
	default:
		return false, fmt.Errorf("journal: unknown entry kind %q", kind)
	}
	var out deleteOutput
	err := card.Call(ctx, tool, map[string]any{"userId": userID, idField: id}, &out)
	return out.Deleted, err
}
