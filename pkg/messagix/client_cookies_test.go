package messagix

import (
	"context"
	"testing"

	"github.com/rs/zerolog"

	"go.mau.fi/mautrix-meta/pkg/messagix/cookies"
	"go.mau.fi/mautrix-meta/pkg/messagix/types"
)

func TestCookieUpdatesEmitEvent(t *testing.T) {
	cli := NewClient(&cookies.Cookies{Platform: types.Facebook}, zerolog.Nop(), &Config{})
	var events []any
	cli.SetEventHandler(func(ctx context.Context, evt any) {
		events = append(events, evt)
	})
	cli.GetHTTP().OnCookiesUpdated(context.Background())
	if len(events) != 1 {
		t.Fatalf("got %d events, want 1", len(events))
	}
	if _, ok := events[0].(*CookiesUpdatedEvent); !ok {
		t.Errorf("got %T, want *CookiesUpdatedEvent", events[0])
	}
}
