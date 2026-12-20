package send_service

import (
	"go.mau.fi/whatsmeow"
	"testing"
	"time"
)

func TestVerifiedRecipientsScopeExpiryAndInvalidation(t *testing.T) {
	var cache verifiedRecipients
	a, b := new(whatsmeow.Client), new(whatsmeow.Client)
	key := recipientSession("one", "user", a)
	now := time.Now()
	cache.set(key, "jid", now)
	for _, other := range []recipientKey{recipientSession("two", "user", a), recipientSession("one", "other", a), recipientSession("one", "user", b)} {
		if cache.get(other, now) != "" {
			t.Fatal("cache crossed session or recipient")
		}
	}
	if cache.get(key, now) != "jid" || cache.get(key, now.Add(5*time.Minute)) != "" {
		t.Fatal("expiry")
	}
	cache.set(key, "jid", now)
	cache.set(key, "", now)
	if cache.get(key, now) != "" {
		t.Fatal("failed send retained")
	}
}
