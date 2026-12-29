package push

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/url"
	"slices"
	"time"

	"github.com/archer-developer/miranda-baby-terminal/internal/cardstream"
	"github.com/archer-developer/miranda-baby-terminal/internal/config"
	"github.com/archer-developer/miranda-baby-terminal/internal/i18n"
	"github.com/archer-developer/miranda-baby-terminal/internal/journal"
)

// Source is the journal-change fan-out (internal/cardstream in production);
// the notifier is one more subscriber next to the /ws/state connections, so
// a push fires on the same events and regardless of what wrote the entry.
type Source interface {
	Subscribe() (ch <-chan cardstream.Message, unsubscribe func())
}

// Deps are the notifier's collaborators, all narrow so tests pass fakes.
type Deps struct {
	Store    *Store
	Sender   Sender
	Origins  *Origins
	Children []config.ChildConfig
	// State reads the child's live state as the given card user.
	State func(ctx context.Context, userID string, child config.ChildConfig) (journal.State, error)
	// Visible lists the children the user may read at the card (the same
	// access probe /ws/state uses), evaluated per push so revoked access
	// stops notifications at once.
	Visible func(ctx context.Context, user string) ([]config.ChildConfig, error)
	Logger  *slog.Logger
}

// Notifier turns journal-change signals into push notifications.
type Notifier struct {
	Deps
}

// NewNotifier builds a Notifier.
func NewNotifier(d Deps) *Notifier {
	if d.Logger == nil {
		d.Logger = slog.Default()
	}
	return &Notifier{Deps: d}
}

// Event phases, also the i18n key suffixes (push_<phase>).
const (
	phaseFeedingStarted  = "feeding_started"
	phaseFeedingFinished = "feeding_finished"
	phaseSleepStarted    = "sleep_started"
	phaseSleepFinished   = "sleep_finished"
	phaseWalkStarted     = "walk_started"
	phaseWalkFinished    = "walk_finished"
	phaseDiaperChanged   = "diaper_changed"
)

// handleTimeout bounds one signal's work: state read, visibility probes and
// every delivery.
const handleTimeout = 30 * time.Second

// Run consumes src until ctx is cancelled. Each signal is handled in its
// own goroutine so a slow push service never delays the next one.
func (n *Notifier) Run(ctx context.Context, src Source) {
	ch, unsubscribe := src.Subscribe()
	defer unsubscribe()
	for {
		select {
		case <-ctx.Done():
			return
		case msg, ok := <-ch:
			if !ok {
				return
			}
			if msg.Type != "changed" {
				continue
			}
			go func() {
				hctx, cancel := context.WithTimeout(ctx, handleTimeout)
				defer cancel()
				n.Handle(hctx, msg)
			}()
		}
	}
}

// classify decides what happened from the thin signal plus the live state.
// The signal says only created/updated; whether a sleep or feeding was
// started or finished is read off the card: the entry is the open one →
// started, otherwise it has ended. An update that leaves the entry open is
// an edit, not an event; diaper updates and every delete are skipped.
func classify(msg cardstream.Message, st journal.State) (phase string, ok bool) {
	created := msg.Action == "created"
	if !created && msg.Action != "updated" {
		return "", false
	}
	// startedOnly yields the phase only for a creation: the same open entry
	// reported as "updated" is an edit.
	startedOnly := func(p string) (string, bool) {
		if !created {
			return "", false
		}
		return p, true
	}
	switch msg.Kind {
	case "diaper":
		return startedOnly(phaseDiaperChanged)
	case "feeding":
		if st.OpenFeeding != nil && st.OpenFeeding.FeedingID == msg.EntryID {
			return startedOnly(phaseFeedingStarted)
		}
		return phaseFeedingFinished, true
	case "sleep":
		for _, open := range []*journal.SleepView{st.OpenSleep, st.StaleSleep} {
			if open != nil && open.SleepID == msg.EntryID {
				return startedOnly(phaseSleepStarted)
			}
		}
		return phaseSleepFinished, true
	case "walk":
		for _, open := range []*journal.WalkView{st.OpenWalk, st.StaleWalk} {
			if open != nil && open.WalkID == msg.EntryID {
				return startedOnly(phaseWalkStarted)
			}
		}
		return phaseWalkFinished, true
	}
	return "", false
}

// Payload is the JSON the service worker shows. Tag collapses a child's
// start and finish of the same journal into one tray entry.
type Payload struct {
	Title string `json:"title"`
	Body  string `json:"body"`
	Tag   string `json:"tag"`
	URL   string `json:"url"`
}

// Handle processes one "changed" signal end to end. Failures are logged and
// dropped: a missed push is recoverable (the app refetches on open), a
// retry storm against a push service is not.
func (n *Notifier) Handle(ctx context.Context, msg cardstream.Message) {
	switch msg.Kind {
	case "feeding", "diaper", "sleep", "walk":
	default:
		return
	}
	if msg.LoggedBy == "" {
		return // deletes carry no actor; nothing to announce anyway
	}
	idx := slices.IndexFunc(n.Children, func(c config.ChildConfig) bool { return c.ID == msg.Child })
	if idx < 0 {
		return
	}
	child := n.Children[idx]

	subs, err := n.Store.All(ctx)
	if err != nil {
		n.Logger.Warn("push: list subscriptions", "error", err)
		return
	}
	if len(subs) == 0 {
		return // no device registered — skip the card round trip
	}

	st, err := n.State(ctx, msg.LoggedBy, child)
	if err != nil {
		n.Logger.Warn("push: read state", "child", child.ID, "error", err)
		return
	}
	phase, ok := classify(msg, st)
	if !ok {
		return
	}

	skipDevice := n.Origins.Lookup(msg.Child, msg.Kind, msg.LoggedBy)
	canSee := map[string]bool{} // per user, probed once per signal
	for _, sub := range subs {
		if skipDevice != "" && sub.DeviceID == skipDevice {
			continue
		}
		see, probed := canSee[sub.User]
		if !probed {
			see = n.userSees(ctx, sub.User, child.ID)
			canSee[sub.User] = see
		}
		if !see {
			continue
		}
		n.deliver(ctx, sub, child, msg.Kind, phase)
	}
}

func (n *Notifier) userSees(ctx context.Context, user, childID string) bool {
	visible, err := n.Visible(ctx, user)
	if err != nil {
		n.Logger.Warn("push: access probe", "user", user, "error", err)
		return false // fail closed: never notify on an unverified access
	}
	return slices.ContainsFunc(visible, func(c config.ChildConfig) bool { return c.ID == childID })
}

func (n *Notifier) deliver(ctx context.Context, sub Subscription, child config.ChildConfig, kind, phase string) {
	lang := sub.Lang
	if !i18n.IsSupported(lang) {
		lang = i18n.Default
	}
	body, err := json.Marshal(Payload{
		Title: child.DisplayName,
		Body:  i18n.Strings(lang)["push_"+phase],
		Tag:   child.ID + ":" + kind,
		URL:   "/",
	})
	if err != nil {
		return
	}
	gone, err := n.Sender.Send(ctx, sub, body)
	switch {
	case gone:
		if derr := n.Store.Delete(ctx, sub.Endpoint, ""); derr != nil {
			n.Logger.Warn("push: drop expired subscription", "error", derr)
		}
	case err != nil:
		// Host only: the endpoint URL itself is a capability, never logged.
		n.Logger.Warn("push: send failed", "user", sub.User, "service", endpointHost(sub.Endpoint), "error", err)
	}
}

func endpointHost(endpoint string) string {
	u, err := url.Parse(endpoint)
	if err != nil {
		return ""
	}
	return u.Host
}
