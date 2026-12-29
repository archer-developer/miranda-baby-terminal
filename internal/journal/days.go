package journal

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/archer-developer/miranda-baby-terminal/internal/config"
)

// Day statistics (spec §5.4, P4): deterministic totals for today and
// yesterday, porting the counting rules of the medical card's ask
// providers (feeding/diaper/sleep_provider.go, ADR 013 §5.2). No LLM — the
// arithmetic is all Go (C9).
//
// Rules kept from the providers:
//   - units never mix: minutes, ml and grams are separate figures; breast
//     milk has no volume, only feedings and minutes;
//   - only recorded quantities enter a sum — an open or amount-less entry
//     is counted but never invents a quantity;
//   - sleep minutes are split across local days by overlap, while count
//     and longest go to the day the sleep started;
//   - an open sleep adds elapsed minutes up to now (capped at 16 h); a
//     stale sleep (>16 h) adds nothing to totals (S-29, S-33).

// daysListLimit is the card's maximum page (spec §5.4); a truncated fetch
// sets incomplete on both days.
const daysListLimit = 200

// Days is GET /api/days: a pair of local days, newer first. By default the
// pair is today/yesterday and the newer window ends at now; with ?date= the
// pair is date/date-1 and both windows are full days (spec §5.4). The JSON
// keys stay today/yesterday — the client reads the actual dates from date.
type Days struct {
	Today       DayStats `json:"today"`
	Yesterday   DayStats `json:"yesterday"`
	GeneratedAt string   `json:"generatedAt"`
}

// DayStats is one local day's totals and entry list.
type DayStats struct {
	Date         string       `json:"date"`
	Feedings     FeedingStats `json:"feedings"`
	Sleep        SleepStats   `json:"sleep"`
	AwakeMinutes int          `json:"awakeMinutes"`
	Diapers      DiaperStats  `json:"diapers"`
	Walks        WalkStats    `json:"walks"`
	Entries      []DayEntry   `json:"entries"`
	Incomplete   bool         `json:"incomplete,omitempty"`
}

// FeedingStats counts every feeding of the day, open ones included;
// minutes and ml only sum what is recorded.
type FeedingStats struct {
	Count         int            `json:"count"`
	ByType        map[string]int `json:"byType"`
	BreastMinutes BreastMinutes  `json:"breastMinutes"`
	Ml            map[string]int `json:"ml"`
	SolidsGrams   int            `json:"solidsGrams"`
	LastAt        string         `json:"lastAt,omitempty"`
	Open          *FeedingView   `json:"open,omitempty"`
}

// BreastMinutes sums each side's recorded minutes; a "both" feeding
// contributes to both sides (the providers' breastSideTotals rule).
type BreastMinutes struct {
	Left  int `json:"left"`
	Right int `json:"right"`
}

// SleepStats: minutes by overlap with the day, count and longest by start
// day. Open marks a sleep still running (elapsed ≤ 16 h).
type SleepStats struct {
	TotalMinutes   int        `json:"totalMinutes"`
	NapMinutes     int        `json:"napMinutes"`
	NightMinutes   int        `json:"nightMinutes"`
	Count          int        `json:"count"`
	LongestMinutes int        `json:"longestMinutes"`
	Open           *OpenSleep `json:"open,omitempty"`
}

// OpenSleep is the day's running sleep: its start and elapsed minutes.
type OpenSleep struct {
	StartedAt      string `json:"startedAt"`
	ElapsedMinutes int    `json:"elapsedMinutes"`
}

// DiaperStats counts changes by type.
type DiaperStats struct {
	Count  int            `json:"count"`
	ByType map[string]int `json:"byType"`
	LastAt string         `json:"lastAt,omitempty"`
}

// OpenWalk is the day's running walk: its start and elapsed minutes.
type OpenWalk struct {
	StartedAt      string `json:"startedAt"`
	ElapsedMinutes int    `json:"elapsedMinutes"`
}

// WalkStats counts the day's walks (by start day) and sums closed durations;
// an open walk (≤ 16 h) adds elapsed minutes and is called out separately.
type WalkStats struct {
	Count        int       `json:"count"`
	TotalMinutes int       `json:"totalMinutes"`
	LastAt       string    `json:"lastAt,omitempty"`
	Open         *OpenWalk `json:"open,omitempty"`
}

// DayEntry is one line of the day's chronological list. Summary is
// localized server-side from the shared i18n catalog (spec §7.8). Type and
// BreastSide ride along for feedings so the Day detail sheet can prefill
// "Указать окончание" and build its undo revert without a second fetch.
type DayEntry struct {
	Kind       string `json:"kind"`
	ID         string `json:"id"`
	StartedAt  string `json:"startedAt"`
	EndedAt    string `json:"endedAt,omitempty"`
	Summary    string `json:"summary"`
	LoggedBy   string `json:"loggedBy,omitempty"`
	Unfinished bool   `json:"unfinished,omitempty"`
	Type       string `json:"type,omitempty"`
	BreastSide string `json:"breastSide,omitempty"`
}

// ComputeDays derives both days from card entries (newest first) and the
// current time in the child's zone. Pure: strings is the i18n catalog used
// for entry summaries. anchor selects the newer day of the pair (any time
// inside it); zero means now, i.e. the default today/yesterday pair. For a
// past anchor the newer window is the full day, not up to now.
func ComputeDays(feedings []Feeding, diapers []Diaper, sleeps []Sleep, walks []Walk, now, anchor time.Time, loc *time.Location, strings map[string]string) (Days, error) {
	local := now.In(loc)
	if !anchor.IsZero() {
		local = anchor.In(loc)
	}
	todayStart := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, loc)
	yesterdayStart := todayStart.AddDate(0, 0, -1)
	newerEnd := todayStart.AddDate(0, 0, 1)
	if now.Before(newerEnd) {
		newerEnd = now
	}

	today := newDayStats(todayStart.Format("2006-01-02"))
	yesterday := newDayStats(yesterdayStart.Format("2006-01-02"))
	// dayOf buckets an entry by the local day it started in; entries
	// outside yesterday..today (a sleep's carried tail) return nil.
	dayOf := func(t time.Time) *DayStats {
		switch {
		case !t.Before(todayStart):
			return &today
		case !t.Before(yesterdayStart):
			return &yesterday
		default:
			return nil
		}
	}

	for _, f := range feedings {
		started, err := ParseCardTime(f.StartedAt, loc)
		if err != nil {
			return Days{}, err
		}
		day := dayOf(started)
		if day == nil {
			continue
		}
		if err := addFeeding(day, f, started, now, loc, strings); err != nil {
			return Days{}, err
		}
	}

	for _, d := range diapers {
		changed, err := ParseCardTime(d.ChangedAt, loc)
		if err != nil {
			return Days{}, err
		}
		day := dayOf(changed)
		if day == nil {
			continue
		}
		day.Diapers.Count++
		day.Diapers.ByType[d.Type]++
		if day.Diapers.LastAt == "" {
			day.Diapers.LastAt = FormatBrowser(changed, loc)
		}
		day.Entries = append(day.Entries, DayEntry{
			Kind: "diaper", ID: d.DiaperID,
			StartedAt: FormatBrowser(changed, loc),
			Summary:   diaperSummary(d, strings),
			LoggedBy:  d.LoggedBy,
		})
	}

	for _, s := range sleeps {
		started, err := ParseCardTime(s.StartedAt, loc)
		if err != nil {
			return Days{}, err
		}
		if err := addSleep(&today, &yesterday, s, started, todayStart, yesterdayStart, now, newerEnd, loc, strings); err != nil {
			return Days{}, err
		}
	}

	for _, w := range walks {
		started, err := ParseCardTime(w.StartedAt, loc)
		if err != nil {
			return Days{}, err
		}
		day := dayOf(started)
		if day == nil {
			continue
		}
		if err := addWalk(day, w, started, now, loc, strings); err != nil {
			return Days{}, err
		}
	}

	// Entries arrive newest first; the lists read chronologically.
	sortEntries(today.Entries)
	sortEntries(yesterday.Entries)

	// Awake = window minutes − sleep minutes in the window (S-36). The
	// windows use real durations, so a DST day stays correct.
	today.AwakeMinutes = max(0, int(newerEnd.Sub(todayStart)/time.Minute)-today.Sleep.TotalMinutes)
	yesterday.AwakeMinutes = max(0, int(todayStart.Sub(yesterdayStart)/time.Minute)-yesterday.Sleep.TotalMinutes)

	return Days{
		Today:       today,
		Yesterday:   yesterday,
		GeneratedAt: FormatBrowser(now, loc),
	}, nil
}

func newDayStats(date string) DayStats {
	return DayStats{
		Date: date,
		Feedings: FeedingStats{
			ByType: map[string]int{"breast": 0, "expressed_milk": 0, "formula": 0, "water": 0, "solids": 0},
			Ml:     map[string]int{"expressed_milk": 0, "formula": 0, "water": 0},
		},
		Diapers: DiaperStats{
			ByType: map[string]int{"wet": 0, "dirty": 0, "mixed": 0, "dry": 0},
		},
		Entries: []DayEntry{},
	}
}

func addFeeding(day *DayStats, f Feeding, started, now time.Time, loc *time.Location, strings map[string]string) error {
	fs := &day.Feedings
	fs.Count++
	fs.ByType[f.Type]++
	if fs.LastAt == "" { // entries arrive newest first: the first is the latest
		fs.LastAt = FormatBrowser(started, loc)
	}

	switch f.Type {
	case "breast":
		if f.BreastSide == "left" || f.BreastSide == "both" {
			if f.LeftMinutes != nil {
				fs.BreastMinutes.Left += *f.LeftMinutes
			}
		}
		if f.BreastSide == "right" || f.BreastSide == "both" {
			if f.RightMinutes != nil {
				fs.BreastMinutes.Right += *f.RightMinutes
			}
		}
	case "expressed_milk", "formula", "water":
		if f.EatenMl != nil {
			fs.Ml[f.Type] += *f.EatenMl
		}
	case "solids":
		for _, food := range f.Foods {
			if food.EatenG != nil {
				fs.SolidsGrams += *food.EatenG
			}
		}
	}

	entry := DayEntry{
		Kind: "feeding", ID: f.FeedingID,
		StartedAt:  FormatBrowser(started, loc),
		Summary:    feedingSummary(f, strings),
		LoggedBy:   f.LoggedBy,
		Unfinished: f.EndedAt == "",
		Type:       f.Type,
		BreastSide: f.BreastSide,
	}
	if f.EndedAt != "" {
		ended, err := ParseCardTime(f.EndedAt, loc)
		if err != nil {
			return err
		}
		entry.EndedAt = FormatBrowser(ended, loc)
	}
	day.Entries = append(day.Entries, entry)

	// The day's open feeding (most recent wins — entries are newest
	// first), for the "Указать окончание" action (§4.4).
	if fs.Open == nil && isOpenFeeding(f, now, loc) {
		view, err := f.View(loc)
		if err != nil {
			return err
		}
		fs.Open = &view
	}
	return nil
}

// addSleep applies the providers' split rule: minutes go to every day the
// sleep overlaps, count and longest to the day it started. An open sleep
// runs to now (capped at 16 h); a stale one adds nothing (S-29, S-33).
// newerEnd bounds the newer day's window: now for the actual today, the
// day's end for a past ?date= pair.
func addSleep(today, yesterday *DayStats, s Sleep, started, todayStart, yesterdayStart, now, newerEnd time.Time, loc *time.Location, strings map[string]string) error {
	end := now
	open := s.EndedAt == ""
	if !open {
		parsed, err := ParseCardTime(s.EndedAt, loc)
		if err != nil {
			return err
		}
		end = parsed
	}
	elapsed := now.Sub(started)
	stale := open && elapsed > staleSleepWindow

	startDay := today
	switch {
	case started.Before(yesterdayStart):
		startDay = nil // only the carried tail can land in these days
	case started.Before(todayStart):
		startDay = yesterday
	}

	if !stale {
		for _, w := range []struct {
			day      *DayStats
			from, to time.Time
		}{
			{today, todayStart, newerEnd},
			{yesterday, yesterdayStart, todayStart},
		} {
			m := overlapMinutes(started, end, w.from, w.to)
			if m == 0 {
				continue
			}
			w.day.Sleep.TotalMinutes += m
			if s.Type == "night" {
				w.day.Sleep.NightMinutes += m
			} else {
				w.day.Sleep.NapMinutes += m
			}
		}
	}

	if startDay != nil && !stale {
		startDay.Sleep.Count++
		if !open {
			if whole := int(end.Sub(started) / time.Minute); whole > startDay.Sleep.LongestMinutes {
				startDay.Sleep.LongestMinutes = whole
			}
		}
		if open && startDay.Sleep.Open == nil {
			startDay.Sleep.Open = &OpenSleep{
				StartedAt:      FormatBrowser(started, loc),
				ElapsedMinutes: int(min(max(elapsed, 0), staleSleepWindow) / time.Minute),
			}
		}
	}

	// The entry list shows the sleep on its start day; a stale sleep is
	// listed (it needs the wake-up sheet) but adds no totals.
	if startDay != nil {
		entry := DayEntry{
			Kind: "sleep", ID: s.SleepID,
			StartedAt:  FormatBrowser(started, loc),
			Summary:    sleepSummary(s, open, int(end.Sub(started)/time.Minute), strings),
			LoggedBy:   s.LoggedBy,
			Unfinished: open,
		}
		if !open {
			entry.EndedAt = FormatBrowser(end, loc)
		}
		startDay.Entries = append(startDay.Entries, entry)
	}
	return nil
}

// addWalk counts a walk on its start day: closed walks add their whole
// duration; an open walk adds elapsed minutes up to now (capped at 16 h),
// and a stale one (> 16 h) adds nothing to totals, like a stale sleep.
func addWalk(day *DayStats, w Walk, started, now time.Time, loc *time.Location, strings map[string]string) error {
	open := w.EndedAt == ""
	elapsed := now.Sub(started)
	stale := open && elapsed > staleWalkWindow

	ws := &day.Walks
	if ws.LastAt == "" { // entries arrive newest first: the first is the latest
		ws.LastAt = FormatBrowser(started, loc)
	}
	var minutes int
	var ended time.Time
	switch {
	case open:
		minutes = int(min(max(elapsed, 0), staleWalkWindow) / time.Minute)
	default:
		parsed, err := ParseCardTime(w.EndedAt, loc)
		if err != nil {
			return err
		}
		ended = parsed
		minutes = max(0, int(ended.Sub(started)/time.Minute))
	}

	if !stale {
		ws.Count++
		ws.TotalMinutes += minutes
		if open && ws.Open == nil {
			ws.Open = &OpenWalk{
				StartedAt:      FormatBrowser(started, loc),
				ElapsedMinutes: int(min(max(elapsed, 0), staleWalkWindow) / time.Minute),
			}
		}
	}

	entry := DayEntry{
		Kind: "walk", ID: w.WalkID,
		StartedAt:  FormatBrowser(started, loc),
		Summary:    walkSummary(open, minutes, strings),
		LoggedBy:   w.LoggedBy,
		Unfinished: open,
	}
	if !open {
		entry.EndedAt = FormatBrowser(ended, loc)
	}
	day.Entries = append(day.Entries, entry)
	return nil
}

// overlapMinutes is whole minutes of [start, end) inside [from, to) — the
// providers' closedSleep.minutesIn.
func overlapMinutes(start, end, from, to time.Time) int {
	if start.Before(from) {
		start = from
	}
	if end.After(to) {
		end = to
	}
	if !end.After(start) {
		return 0
	}
	return int(end.Sub(start) / time.Minute)
}

func sortEntries(entries []DayEntry) {
	// Parse instead of comparing strings: on a DST fall-back day the same
	// local time carries two offsets and string order would lie.
	key := func(e DayEntry) time.Time {
		t, _ := time.Parse(time.RFC3339, e.StartedAt)
		return t
	}
	sort.SliceStable(entries, func(i, j int) bool { return key(entries[i]).Before(key(entries[j])) })
}

// --- localized summaries (the shared i18n catalog, spec §7.8) ---

func tr(catalog map[string]string, key string, args ...any) string {
	format, ok := catalog[key]
	if !ok {
		return key
	}
	if len(args) == 0 {
		return format
	}
	return fmt.Sprintf(format, args...)
}

func feedingSummary(f Feeding, catalog map[string]string) string {
	summary := tr(catalog, "feeding.type."+f.Type)
	var details []string
	switch f.Type {
	case "breast":
		if f.BreastSide != "" {
			summary += " (" + tr(catalog, "breast."+f.BreastSide) + ")"
		}
		switch {
		case f.LeftMinutes != nil && f.RightMinutes != nil:
			details = append(details, tr(catalog, "summary.breastBoth", *f.LeftMinutes, *f.RightMinutes))
		case f.LeftMinutes != nil:
			details = append(details, tr(catalog, "unit.min", *f.LeftMinutes))
		case f.RightMinutes != nil:
			details = append(details, tr(catalog, "unit.min", *f.RightMinutes))
		}
	case "expressed_milk", "formula", "water":
		if f.EatenMl != nil {
			details = append(details, tr(catalog, "unit.ml", *f.EatenMl))
		}
		if f.Type == "formula" && f.FormulaName != "" {
			details = append(details, f.FormulaName)
		}
	case "solids":
		var foods []string
		for _, food := range f.Foods {
			name := food.Food
			if food.EatenG != nil {
				name += " " + tr(catalog, "unit.g", *food.EatenG)
			}
			foods = append(foods, name)
		}
		if len(foods) > 0 {
			details = append(details, joinList(foods))
		}
	}
	if f.EndedAt == "" {
		details = append(details, tr(catalog, "entry.unfinished"))
	}
	return joinSummary(summary, details)
}

func diaperSummary(d Diaper, catalog map[string]string) string {
	summary := tr(catalog, "diaper.type."+d.Type)
	var stool []string
	if d.StoolColor != "" {
		stool = append(stool, tr(catalog, "stool.color."+d.StoolColor))
	}
	if d.StoolConsistency != "" {
		stool = append(stool, tr(catalog, "stool.consistency."+d.StoolConsistency))
	}
	if len(stool) > 0 {
		summary += " (" + joinList(stool) + ")"
	}
	return summary
}

func walkSummary(open bool, minutes int, catalog map[string]string) string {
	head := tr(catalog, "kind.walk")
	if open {
		return joinSummary(head, []string{tr(catalog, "entry.unfinished")})
	}
	return joinSummary(head, []string{formatMinutes(minutes, catalog)})
}

func sleepSummary(s Sleep, open bool, minutes int, catalog map[string]string) string {
	summary := tr(catalog, "sleep.type."+s.Type)
	if open {
		return joinSummary(summary, []string{tr(catalog, "entry.noWake")})
	}
	return joinSummary(summary, []string{formatMinutes(minutes, catalog)})
}

func formatMinutes(m int, catalog map[string]string) string {
	switch {
	case m < 60:
		return tr(catalog, "unit.min", m)
	case m%60 == 0:
		return tr(catalog, "unit.hour", m/60)
	default:
		return tr(catalog, "duration.hm", m/60, m%60)
	}
}

func joinList(parts []string) string { return strings.Join(parts, ", ") }

func joinSummary(head string, details []string) string {
	if len(details) == 0 {
		return head
	}
	return head + " · " + joinList(details)
}

// FetchDays pulls the §5.4 windows and computes both days: feedings and
// diapers yesterday..today, sleeps yesterday-1..today (a sleep that began
// the night before yesterday can still have minutes in yesterday, S-34).
// anchor selects the newer day (?date=); zero means the default today.
func FetchDays(ctx context.Context, card CardClient, userID string, child config.ChildConfig, now, anchor time.Time, catalog map[string]string) (Days, error) {
	loc, err := time.LoadLocation(child.Timezone)
	if err != nil {
		return Days{}, fmt.Errorf("journal: child %s timezone: %w", child.ID, err)
	}
	today := now.In(loc)
	if !anchor.IsZero() {
		today = anchor.In(loc)
	}
	day := func(offset int) string { return today.AddDate(0, 0, offset).Format("2006-01-02") }

	feedings, feedingsTruncated, err := ListFeedings(ctx, card, userID, child.ID, day(-1), day(0), daysListLimit)
	if err != nil {
		return Days{}, err
	}
	diapers, diapersTruncated, err := ListDiapers(ctx, card, userID, child.ID, day(-1), day(0), daysListLimit)
	if err != nil {
		return Days{}, err
	}
	sleeps, sleepsTruncated, err := ListSleeps(ctx, card, userID, child.ID, day(-2), day(0), daysListLimit)
	if err != nil {
		return Days{}, err
	}
	walks, walksTruncated, err := ListWalks(ctx, card, userID, child.ID, day(-1), day(0), daysListLimit)
	if err != nil {
		return Days{}, err
	}

	days, err := ComputeDays(feedings, diapers, sleeps, walks, now, anchor, loc, catalog)
	if err != nil {
		return Days{}, err
	}
	if feedingsTruncated || diapersTruncated || sleepsTruncated || walksTruncated {
		days.Today.Incomplete = true
		days.Yesterday.Incomplete = true
	}
	return days, nil
}
