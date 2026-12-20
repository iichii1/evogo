package send_service

import (
	"sync"
	"time"
	"weak"

	"go.mau.fi/whatsmeow"
)

// Client identity isolates pairings without keeping disconnected clients alive.
type recipientKey struct {
	instance, phone string
	client          weak.Pointer[whatsmeow.Client]
}
type verifiedRecipient struct {
	jid   string
	until time.Time
}
type verifiedRecipients struct {
	mu      sync.Mutex
	entries map[recipientKey]verifiedRecipient
}

func (v *verifiedRecipients) get(k recipientKey, now time.Time) string {
	v.mu.Lock()
	defer v.mu.Unlock()
	e := v.entries[k]
	if !now.Before(e.until) {
		delete(v.entries, k)
		return ""
	}
	return e.jid
}
func (v *verifiedRecipients) set(k recipientKey, jid string, now time.Time) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if jid == "" {
		delete(v.entries, k)
		return
	}
	if v.entries == nil {
		v.entries = make(map[recipientKey]verifiedRecipient)
	}
	// Fixed upper bound, constant work even under a burst of new recipients.
	if len(v.entries) >= 4096 {
		for key := range v.entries {
			delete(v.entries, key)
			break
		}
	}
	v.entries[k] = verifiedRecipient{jid, now.Add(5 * time.Minute)}
}
func recipientSession(instance, phone string, c *whatsmeow.Client) recipientKey {
	return recipientKey{instance, phone, weak.Make(c)}
}
