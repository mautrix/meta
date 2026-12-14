package igconnector

import (
	"testing"
	"time"

	"maunium.net/go/mautrix/bridgev2/database"

	"go.mau.fi/mautrix-meta/pkg/metaid"
)

func TestNewestPostbackMessage(t *testing.T) {
	now := time.Now()
	older := &database.Message{Timestamp: now.Add(-time.Hour), Metadata: &metaid.MessageMetadata{
		PostbackButtons: []*metaid.PostbackButton{{Title: "Old"}},
	}}
	plain := &database.Message{Timestamp: now, Metadata: &metaid.MessageMetadata{}}
	newer := &database.Message{Timestamp: now.Add(time.Minute), Metadata: &metaid.MessageMetadata{
		QuickReplies: []*metaid.PostbackButton{{Title: "New", CTAType: metaid.CTATypeQuickReply}},
	}}
	if got := newestPostbackMessage([]*database.Message{older, plain, newer}); got != newer {
		t.Fatalf("newest button message = %#v", got)
	}
	if got := newestPostbackMessage([]*database.Message{plain, {Metadata: &metaid.MessageMetadata{}}}); got != nil {
		t.Fatal("messages without buttons must be skipped")
	}
}
