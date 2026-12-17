package push

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	webpush "github.com/SherClockHolmes/webpush-go"
)

// sendTimeout bounds one delivery so a slow push service cannot stall the
// notifier's goroutine.
const sendTimeout = 10 * time.Second

// Sender delivers one encrypted payload. gone reports that the push service
// said the subscription no longer exists (404/410) and it should be dropped.
type Sender interface {
	Send(ctx context.Context, sub Subscription, payload []byte) (gone bool, err error)
}

// VAPID is the application-server key pair plus the contact claim.
type VAPID struct {
	PublicKey  string
	PrivateKey string
	Subject    string
}

type webPushSender struct {
	vapid  VAPID
	client *http.Client
}

// NewSender builds the production Sender on webpush-go.
func NewSender(v VAPID) Sender {
	return &webPushSender{vapid: v, client: &http.Client{Timeout: sendTimeout}}
}

func (s *webPushSender) Send(ctx context.Context, sub Subscription, payload []byte) (bool, error) {
	resp, err := webpush.SendNotificationWithContext(ctx, payload, &webpush.Subscription{
		Endpoint: sub.Endpoint,
		Keys:     webpush.Keys{P256dh: sub.P256dh, Auth: sub.Auth},
	}, &webpush.Options{
		HTTPClient:      s.client,
		Subscriber:      libSubscriber(s.vapid.Subject),
		VAPIDPublicKey:  s.vapid.PublicKey,
		VAPIDPrivateKey: s.vapid.PrivateKey,
		TTL:             3600,
		Urgency:         webpush.UrgencyHigh,
	})
	if err != nil {
		return false, fmt.Errorf("push/Send: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	// The reason (e.g. Apple's {"reason":"BadJwtToken"}) is what makes a 403
	// diagnosable; push services return short, non-secret bodies.
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))

	switch {
	case resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusGone:
		return true, nil
	case resp.StatusCode >= 300:
		return false, fmt.Errorf("push/Send: push service answered %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	return false, nil
}

// libSubscriber adapts the configured contact claim to what webpush-go
// expects: the library prepends "mailto:" to anything that is not an https:
// URL, so a "mailto:" subject would reach the push service as
// "mailto:mailto:…". FCM tolerates that; Apple's push service rejects the
// token with 403 BadJwtToken.
func libSubscriber(subject string) string {
	return strings.TrimPrefix(subject, "mailto:")
}

// GenerateVAPID creates a fresh key pair for `-gen-vapid`.
func GenerateVAPID() (privateKey, publicKey string, err error) {
	privateKey, publicKey, err = webpush.GenerateVAPIDKeys()
	if err != nil {
		return "", "", fmt.Errorf("push/GenerateVAPID: %w", err)
	}
	return privateKey, publicKey, nil
}
