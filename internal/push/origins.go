package push

import (
	"sync"
	"time"
)

// originTTL bounds how long a write's device is remembered. The card's
// signal normally arrives within a second of the write; 15 s covers a slow
// SSE hop without letting a stale entry suppress a later, unrelated change.
const originTTL = 15 * time.Second

// Origins remembers which device just wrote which journal, so the notifier
// can skip that device: the person who tapped "start feeding" already knows.
// The card's signal carries only the user (loggedBy), not the device, so the
// BFF notes the writing device itself when it handles the write. Memory-only
// and short-lived — it is a de-duplication hint, not data.
type Origins struct {
	mu  sync.Mutex
	now func() time.Time
	m   map[originKey]origin
}

type originKey struct{ child, kind, user string }

type origin struct {
	device string
	until  time.Time
}

// NewOrigins builds an empty memory.
func NewOrigins() *Origins {
	return &Origins{now: time.Now, m: make(map[originKey]origin)}
}

// Mark records that device (acting as user) is writing kind for child.
func (o *Origins) Mark(child, kind, user, device string) {
	if device == "" {
		return
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	now := o.now()
	for k, v := range o.m { // opportunistic sweep keeps the map bounded
		if now.After(v.until) {
			delete(o.m, k)
		}
	}
	o.m[originKey{child, kind, user}] = origin{device: device, until: now.Add(originTTL)}
}

// Lookup returns the device that recently wrote kind for child as user, or
// "" when none is remembered (a voice write, or an expired entry).
func (o *Origins) Lookup(child, kind, user string) string {
	o.mu.Lock()
	defer o.mu.Unlock()
	v, ok := o.m[originKey{child, kind, user}]
	if !ok || o.now().After(v.until) {
		return ""
	}
	return v.device
}
