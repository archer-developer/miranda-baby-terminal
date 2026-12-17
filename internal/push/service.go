package push

import "context"

// Service is what the HTTP layer talks to: registration plus the
// write-origin memory, behind the narrow httpserver.Pusher interface.
type Service struct {
	store     *Store
	origins   *Origins
	publicKey string
}

// NewService wires a Service; publicKey is the VAPID public key the PWA
// subscribes with.
func NewService(store *Store, origins *Origins, publicKey string) *Service {
	return &Service{store: store, origins: origins, publicKey: publicKey}
}

// PublicKey is the VAPID application server key.
func (s *Service) PublicKey() string { return s.publicKey }

// Save registers or refreshes a device subscription.
func (s *Service) Save(ctx context.Context, sub Subscription) error {
	return s.store.Upsert(ctx, sub)
}

// Remove drops a subscription owned by user.
func (s *Service) Remove(ctx context.Context, endpoint, user string) error {
	return s.store.Delete(ctx, endpoint, user)
}

// MarkOrigin records the device behind a write; see Origins.
func (s *Service) MarkOrigin(child, kind, user, device string) {
	s.origins.Mark(child, kind, user, device)
}
