package connector

import (
	"testing"
	"time"

	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/networkid"
)

func TestSortAndDedupHistory(t *testing.T) {
	msg := func(id string, ts int64) *bridgev2.BackfillMessage {
		return &bridgev2.BackfillMessage{ID: networkid.MessageID(id), Timestamp: time.UnixMilli(ts), StreamOrder: ts}
	}
	// Newest page first, then older pages, with one message repeated across a page boundary.
	input := []*bridgev2.BackfillMessage{
		msg("e", 500), msg("f", 600),
		msg("c", 300), msg("d", 400), msg("e", 500),
		msg("a", 100), msg("b", 200),
	}
	got := sortAndDedupHistory(input)
	want := []string{"a", "b", "c", "d", "e", "f"}
	if len(got) != len(want) {
		t.Fatalf("expected %d messages, got %d", len(want), len(got))
	}
	for i, id := range want {
		if string(got[i].ID) != id {
			t.Errorf("position %d: expected %s, got %s", i, id, got[i].ID)
		}
	}
}

func TestSortAndDedupHistoryEmpty(t *testing.T) {
	if got := sortAndDedupHistory(nil); len(got) != 0 {
		t.Fatalf("expected no messages, got %d", len(got))
	}
}
