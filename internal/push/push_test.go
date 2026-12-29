package push

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/archer-developer/miranda-baby-terminal/internal/cardstream"
	"github.com/archer-developer/miranda-baby-terminal/internal/config"
	"github.com/archer-developer/miranda-baby-terminal/internal/journal"
)

var kid = config.ChildConfig{ID: "kid", DisplayName: "Малыш", Timezone: "UTC"}

func newStore(t *testing.T) *Store {
	t.Helper()
	s, err := OpenStore(":memory:")
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func sub(endpoint, user, device, lang string) Subscription {
	return Subscription{Endpoint: endpoint, P256dh: "p", Auth: "a", User: user, DeviceID: device, Lang: lang}
}

func TestStore_UpsertReplacesOwnerOfEndpoint(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()
	require.NoError(t, s.Upsert(ctx, sub("https://push.example/1", "anna", "dev-aaaaaaaa", "ru")))
	require.NoError(t, s.Upsert(ctx, sub("https://push.example/1", "boris", "dev-aaaaaaaa", "en")))

	all, err := s.All(ctx)
	require.NoError(t, err)
	require.Len(t, all, 1)
	assert.Equal(t, "boris", all[0].User)
	assert.Equal(t, "en", all[0].Lang)
}

func TestStore_DeleteIsScopedToUser(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()
	require.NoError(t, s.Upsert(ctx, sub("https://push.example/1", "anna", "dev-aaaaaaaa", "ru")))

	require.NoError(t, s.Delete(ctx, "https://push.example/1", "boris"))
	all, _ := s.All(ctx)
	assert.Len(t, all, 1, "another user must not unsubscribe anna's device")

	require.NoError(t, s.Delete(ctx, "https://push.example/1", "anna"))
	all, _ = s.All(ctx)
	assert.Empty(t, all)
}

func TestOrigins_ExpireAndScope(t *testing.T) {
	o := NewOrigins()
	now := time.Now()
	o.now = func() time.Time { return now }

	o.Mark("kid", "sleep", "anna", "dev-1")
	assert.Equal(t, "dev-1", o.Lookup("kid", "sleep", "anna"))
	assert.Empty(t, o.Lookup("kid", "sleep", "boris"), "another user's write is not this device's")
	assert.Empty(t, o.Lookup("kid", "feeding", "anna"))

	now = now.Add(originTTL + time.Second)
	assert.Empty(t, o.Lookup("kid", "sleep", "anna"))
}

func openSleep(id string) *journal.SleepView     { return &journal.SleepView{SleepID: id} }
func openWalk(id string) *journal.WalkView       { return &journal.WalkView{WalkID: id} }
func openFeeding(id string) *journal.FeedingView { return &journal.FeedingView{FeedingID: id} }

func TestClassify(t *testing.T) {
	cases := []struct {
		name  string
		msg   cardstream.Message
		state journal.State
		want  string
	}{
		{"diaper created", cardstream.Message{Kind: "diaper", Action: "created", EntryID: "d1"}, journal.State{}, phaseDiaperChanged},
		{"diaper edited", cardstream.Message{Kind: "diaper", Action: "updated", EntryID: "d1"}, journal.State{}, ""},
		{"sleep started", cardstream.Message{Kind: "sleep", Action: "created", EntryID: "s1"}, journal.State{OpenSleep: openSleep("s1")}, phaseSleepStarted},
		{"sleep finished", cardstream.Message{Kind: "sleep", Action: "updated", EntryID: "s1"}, journal.State{}, phaseSleepFinished},
		{"sleep edited while open", cardstream.Message{Kind: "sleep", Action: "updated", EntryID: "s1"}, journal.State{OpenSleep: openSleep("s1")}, ""},
		{"backfilled sleep counts as finished", cardstream.Message{Kind: "sleep", Action: "created", EntryID: "s2"}, journal.State{OpenSleep: openSleep("s1")}, phaseSleepFinished},
		{"feeding started", cardstream.Message{Kind: "feeding", Action: "created", EntryID: "f1"}, journal.State{OpenFeeding: openFeeding("f1")}, phaseFeedingStarted},
		{"feeding finished", cardstream.Message{Kind: "feeding", Action: "updated", EntryID: "f1"}, journal.State{}, phaseFeedingFinished},
		{"instant bottle feeding", cardstream.Message{Kind: "feeding", Action: "created", EntryID: "f2"}, journal.State{}, phaseFeedingFinished},
		{"delete", cardstream.Message{Kind: "feeding", Action: "deleted", EntryID: "f1"}, journal.State{}, ""},
		{"walk started", cardstream.Message{Kind: "walk", Action: "created", EntryID: "w1"}, journal.State{OpenWalk: openWalk("w1")}, phaseWalkStarted},
		{"walk finished", cardstream.Message{Kind: "walk", Action: "updated", EntryID: "w1"}, journal.State{}, phaseWalkFinished},
		{"stale walk edited while open", cardstream.Message{Kind: "walk", Action: "updated", EntryID: "w1"}, journal.State{StaleWalk: openWalk("w1")}, ""},
		{"stale walk finished", cardstream.Message{Kind: "walk", Action: "updated", EntryID: "w1"}, journal.State{}, phaseWalkFinished},
		{"backfilled walk counts as finished", cardstream.Message{Kind: "walk", Action: "created", EntryID: "w2"}, journal.State{}, phaseWalkFinished},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := classify(tc.msg, tc.state)
			assert.Equal(t, tc.want != "", ok)
			assert.Equal(t, tc.want, got)
		})
	}
}

type sent struct {
	sub     Subscription
	payload Payload
}

type fakeSender struct {
	mu   sync.Mutex
	sent []sent
	gone map[string]bool
	err  error
}

func (f *fakeSender) Send(_ context.Context, s Subscription, payload []byte) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var p Payload
	if err := json.Unmarshal(payload, &p); err != nil {
		return false, err
	}
	f.sent = append(f.sent, sent{sub: s, payload: p})
	return f.gone[s.Endpoint], f.err
}

type fixture struct {
	n       *Notifier
	store   *Store
	sender  *fakeSender
	origins *Origins
	state   journal.State
	visible map[string][]config.ChildConfig
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{
		store:   newStore(t),
		sender:  &fakeSender{gone: map[string]bool{}},
		origins: NewOrigins(),
		visible: map[string][]config.ChildConfig{"anna": {kid}, "boris": {kid}},
	}
	f.n = NewNotifier(Deps{
		Store:    f.store,
		Sender:   f.sender,
		Origins:  f.origins,
		Children: []config.ChildConfig{kid},
		State: func(context.Context, string, config.ChildConfig) (journal.State, error) {
			return f.state, nil
		},
		Visible: func(_ context.Context, user string) ([]config.ChildConfig, error) {
			v, ok := f.visible[user]
			if !ok {
				return nil, errors.New("probe failed")
			}
			return v, nil
		},
	})
	return f
}

func (f *fixture) subscribe(t *testing.T, s Subscription) {
	t.Helper()
	require.NoError(t, f.store.Upsert(context.Background(), s))
}

func sleepStarted() cardstream.Message {
	return cardstream.Message{Type: "changed", Kind: "sleep", Action: "created", Child: "kid", EntryID: "s1", LoggedBy: "anna"}
}

func TestHandle_NotifiesEveryDeviceInTheirLanguage(t *testing.T) {
	f := newFixture(t)
	f.state = journal.State{OpenSleep: openSleep("s1")}
	f.subscribe(t, sub("https://p.example/a", "anna", "dev-aaaaaaaa", "ru"))
	f.subscribe(t, sub("https://p.example/b", "boris", "dev-bbbbbbbb", "en"))

	f.n.Handle(context.Background(), sleepStarted())

	require.Len(t, f.sender.sent, 2)
	byEndpoint := map[string]Payload{}
	for _, s := range f.sender.sent {
		byEndpoint[s.sub.Endpoint] = s.payload
	}
	assert.Equal(t, "Уснул", byEndpoint["https://p.example/a"].Body)
	assert.Equal(t, "Fell asleep", byEndpoint["https://p.example/b"].Body)
	assert.Equal(t, "Малыш", byEndpoint["https://p.example/a"].Title)
	assert.Equal(t, "kid:sleep", byEndpoint["https://p.example/a"].Tag)
}

func TestHandle_SkipsTheWritingDevice(t *testing.T) {
	f := newFixture(t)
	f.state = journal.State{OpenSleep: openSleep("s1")}
	f.subscribe(t, sub("https://p.example/a", "anna", "dev-aaaaaaaa", "ru"))
	f.subscribe(t, sub("https://p.example/a2", "anna", "dev-a2a2a2a2", "ru"))
	f.origins.Mark("kid", "sleep", "anna", "dev-aaaaaaaa")

	f.n.Handle(context.Background(), sleepStarted())

	require.Len(t, f.sender.sent, 1)
	assert.Equal(t, "https://p.example/a2", f.sender.sent[0].sub.Endpoint, "anna's other device is still told")
}

func TestHandle_SkipsUsersWithoutAccess(t *testing.T) {
	f := newFixture(t)
	f.state = journal.State{OpenSleep: openSleep("s1")}
	f.visible["boris"] = nil
	f.subscribe(t, sub("https://p.example/a", "anna", "dev-aaaaaaaa", "ru"))
	f.subscribe(t, sub("https://p.example/b", "boris", "dev-bbbbbbbb", "ru"))

	f.n.Handle(context.Background(), sleepStarted())

	require.Len(t, f.sender.sent, 1)
	assert.Equal(t, "anna", f.sender.sent[0].sub.User)
}

func TestHandle_FailsClosedWhenAccessProbeFails(t *testing.T) {
	f := newFixture(t)
	f.state = journal.State{OpenSleep: openSleep("s1")}
	f.subscribe(t, sub("https://p.example/c", "carol", "dev-cccccccc", "ru")) // no probe entry → error

	f.n.Handle(context.Background(), sleepStarted())

	assert.Empty(t, f.sender.sent)
}

func TestHandle_DropsGoneSubscriptions(t *testing.T) {
	f := newFixture(t)
	f.state = journal.State{OpenSleep: openSleep("s1")}
	f.subscribe(t, sub("https://p.example/a", "anna", "dev-aaaaaaaa", "ru"))
	f.sender.gone["https://p.example/a"] = true

	f.n.Handle(context.Background(), sleepStarted())

	all, err := f.store.All(context.Background())
	require.NoError(t, err)
	assert.Empty(t, all)
}

func TestHandle_IgnoresDeletesAndUnknownChildren(t *testing.T) {
	f := newFixture(t)
	f.subscribe(t, sub("https://p.example/a", "anna", "dev-aaaaaaaa", "ru"))

	f.n.Handle(context.Background(), cardstream.Message{Type: "changed", Kind: "sleep", Action: "deleted", Child: "kid", EntryID: "s1"})
	f.n.Handle(context.Background(), cardstream.Message{Type: "changed", Kind: "sleep", Action: "created", Child: "other", EntryID: "s1", LoggedBy: "anna"})
	f.n.Handle(context.Background(), cardstream.Message{Type: "changed", Kind: "vital_signs", Action: "created", Child: "kid", EntryID: "v1", LoggedBy: "anna"})

	assert.Empty(t, f.sender.sent)
}

type fakeSource struct{ ch chan cardstream.Message }

func (f fakeSource) Subscribe() (<-chan cardstream.Message, func()) { return f.ch, func() {} }

func TestRun_HandlesChangedSignalsUntilCancelled(t *testing.T) {
	f := newFixture(t)
	f.state = journal.State{OpenSleep: openSleep("s1")}
	f.subscribe(t, sub("https://p.example/a", "anna", "dev-aaaaaaaa", "en"))

	src := fakeSource{ch: make(chan cardstream.Message, 2)}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { f.n.Run(ctx, src); close(done) }()

	src.ch <- cardstream.Message{Type: "resync"} // not a change: ignored
	src.ch <- sleepStarted()

	require.Eventually(t, func() bool {
		f.sender.mu.Lock()
		defer f.sender.mu.Unlock()
		return len(f.sender.sent) == 1
	}, 2*time.Second, 10*time.Millisecond)

	cancel()
	<-done
}

func TestLibSubscriber_NoDoubleMailto(t *testing.T) {
	assert.Equal(t, "me@example.com", libSubscriber("mailto:me@example.com"), "the library re-adds mailto:")
	assert.Equal(t, "https://baby.example.com", libSubscriber("https://baby.example.com"))
}

func TestEndpointHost_NeverTheFullEndpoint(t *testing.T) {
	assert.Equal(t, "web.push.apple.com", endpointHost("https://web.push.apple.com/secret-token"))
	assert.Empty(t, endpointHost("://bad"))
}
