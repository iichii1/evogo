package whatsmeow_service

import (
	"context"
	"testing"

	"go.mau.fi/whatsmeow/types"
)

type presenceStateRecorder struct{ states []types.Presence }

func (r *presenceStateRecorder) SendPresence(_ context.Context, state types.Presence) error {
	r.states = append(r.states, state)
	return nil
}

func TestAdvancedAlwaysOnlineChangeAppliesPresenceImmediately(t *testing.T) {
	recorder := &presenceStateRecorder{}
	if err := sendPresenceForAlwaysOnline(recorder, true); err != nil {
		t.Fatal(err)
	}
	if err := sendPresenceForAlwaysOnline(recorder, false); err != nil {
		t.Fatal(err)
	}
	want := []types.Presence{types.PresenceAvailable, types.PresenceUnavailable}
	if len(recorder.states) != len(want) {
		t.Fatalf("presence states = %v, want %v", recorder.states, want)
	}
	for i := range want {
		if recorder.states[i] != want[i] {
			t.Fatalf("presence state %d = %q, want %q", i, recorder.states[i], want[i])
		}
	}
}
