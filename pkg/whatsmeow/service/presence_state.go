package whatsmeow_service

import (
	"context"

	"go.mau.fi/whatsmeow/types"
)

type presenceSender interface {
	SendPresence(context.Context, types.Presence) error
}

func sendPresenceForAlwaysOnline(sender presenceSender, alwaysOnline bool) error {
	state := types.PresenceUnavailable
	if alwaysOnline {
		state = types.PresenceAvailable
	}
	return sender.SendPresence(context.Background(), state)
}
