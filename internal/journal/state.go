package journal

import (
	"context"
	"fmt"
	"time"

	"github.com/archer-developer/miranda-baby-terminal/internal/config"
)

// Open-feeding window (spec §4.4): a matching feeding older than this is
// not "open" — it shows in the Day list as unfinished instead.
const openFeedingWindow = 4 * time.Hour

// Stale-sleep threshold (spec §5.3): an open sleep older than this is
// reported as staleSleep and never offered for one-tap finish.
const staleSleepWindow = 16 * time.Hour

// staleWalkWindow matches the card's longest accepted walk (16 h): an open
// walk older than this cannot be finished without an explicit end time.
const staleWalkWindow = 16 * time.Hour

// stateListLimit is the card's maximum page; the state windows are short
// enough that 200 entries cover them in practice.
const stateListLimit = 200

// State is GET /api/state (spec S-6): everything the main screen needs to
// render its buttons and timers, computed deterministically from the card.
type State struct {
	ServerTime        string       `json:"serverTime"`
	OpenFeeding       *FeedingView `json:"openFeeding,omitempty"`
	ExtraOpenFeedings int          `json:"extraOpenFeedings,omitempty"`
	OpenSleep         *SleepView   `json:"openSleep,omitempty"`
	StaleSleep        *SleepView   `json:"staleSleep,omitempty"`
	LastFeeding       *FeedingView `json:"lastFeeding,omitempty"`
	LastDiaper        *DiaperView  `json:"lastDiaper,omitempty"`
	LastSleepEnd      string       `json:"lastSleepEnd,omitempty"`
	OpenWalk          *WalkView    `json:"openWalk,omitempty"`
	StaleWalk         *WalkView    `json:"staleWalk,omitempty"`
	LastWalkEnd       string       `json:"lastWalkEnd,omitempty"`
}

// ComputeState derives the state from card entries (newest first) and the
// current time in the child's zone. Pure: the cross-device flow (a feeding
// started by voice appears here) is just a fresh fetch + this function.
func ComputeState(feedings []Feeding, diapers []Diaper, sleeps []Sleep, walks []Walk, now time.Time, loc *time.Location) (State, error) {
	state := State{ServerTime: FormatBrowser(now, loc)}

	var open []Feeding
	for _, f := range feedings {
		if !isOpenFeeding(f, now, loc) {
			continue
		}
		open = append(open, f)
	}
	if len(open) > 0 {
		// Entries arrive newest first; the first match is the most recent.
		view, err := open[0].View(loc)
		if err != nil {
			return State{}, err
		}
		state.OpenFeeding = &view
		state.ExtraOpenFeedings = len(open) - 1
	}

	for _, f := range feedings {
		if f.EndedAt == "" {
			continue
		}
		view, err := f.View(loc)
		if err != nil {
			return State{}, err
		}
		state.LastFeeding = &view
		break
	}

	if len(diapers) > 0 {
		view, err := diapers[0].View(loc)
		if err != nil {
			return State{}, err
		}
		state.LastDiaper = &view
	}

	for _, s := range sleeps {
		if s.EndedAt != "" {
			continue // a closed sleep is never open — skip it, keep scanning
		}
		started, err := ParseCardTime(s.StartedAt, loc)
		if err != nil {
			return State{}, err
		}
		view, err := s.View(loc)
		if err != nil {
			return State{}, err
		}
		if now.Sub(started) > staleSleepWindow {
			state.StaleSleep = &view
		} else {
			state.OpenSleep = &view
		}
		break // the card guarantees at most one open sleep
	}

	for _, s := range sleeps {
		if s.EndedAt == "" {
			continue
		}
		ended, err := ParseCardTime(s.EndedAt, loc)
		if err != nil {
			return State{}, err
		}
		state.LastSleepEnd = FormatBrowser(ended, loc)
		break
	}

	for _, w := range walks {
		if w.EndedAt != "" {
			continue // a closed walk is never open — skip it, keep scanning
		}
		started, err := ParseCardTime(w.StartedAt, loc)
		if err != nil {
			return State{}, err
		}
		view, err := w.View(loc)
		if err != nil {
			return State{}, err
		}
		if now.Sub(started) > staleWalkWindow {
			state.StaleWalk = &view
		} else {
			state.OpenWalk = &view
		}
		break // the card guarantees at most one open walk
	}

	for _, w := range walks {
		if w.EndedAt == "" {
			continue
		}
		ended, err := ParseCardTime(w.EndedAt, loc)
		if err != nil {
			return State{}, err
		}
		state.LastWalkEnd = FormatBrowser(ended, loc)
		break
	}

	return state, nil
}

// isOpenFeeding is the spec §4.4 definition: no end, no recorded quantities
// (a voice-logged bottle with eatenMl is never open), a timed type, and a
// start within the last 4 hours.
func isOpenFeeding(f Feeding, now time.Time, loc *time.Location) bool {
	if f.EndedAt != "" || f.LeftMinutes != nil || f.RightMinutes != nil || f.EatenMl != nil {
		return false
	}
	switch f.Type {
	case "breast", "expressed_milk", "formula":
	default:
		return false
	}
	started, err := ParseCardTime(f.StartedAt, loc)
	if err != nil {
		return false
	}
	elapsed := now.Sub(started)
	return elapsed >= 0 && elapsed <= openFeedingWindow
}

// FetchState pulls the windows the state needs and computes it.
// Windows are child-local calendar days: feedings/diapers yesterday..today,
// sleeps and walks today-2..today (an open sleep or stale walk may have
// started two nights ago).
func FetchState(ctx context.Context, card CardClient, userID string, child config.ChildConfig, now time.Time) (State, error) {
	loc, err := time.LoadLocation(child.Timezone)
	if err != nil {
		return State{}, fmt.Errorf("journal: child %s timezone: %w", child.ID, err)
	}
	today := now.In(loc)
	day := func(offset int) string { return today.AddDate(0, 0, offset).Format("2006-01-02") }

	feedings, _, err := ListFeedings(ctx, card, userID, child.ID, day(-1), day(0), stateListLimit)
	if err != nil {
		return State{}, err
	}
	diapers, _, err := ListDiapers(ctx, card, userID, child.ID, day(-1), day(0), stateListLimit)
	if err != nil {
		return State{}, err
	}
	sleeps, _, err := ListSleeps(ctx, card, userID, child.ID, day(-2), day(0), stateListLimit)
	if err != nil {
		return State{}, err
	}
	walks, _, err := ListWalks(ctx, card, userID, child.ID, day(-2), day(0), stateListLimit)
	if err != nil {
		return State{}, err
	}

	return ComputeState(feedings, diapers, sleeps, walks, now, loc)
}
