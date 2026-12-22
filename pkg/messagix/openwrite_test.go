package messagix

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/rs/zerolog"

	"go.mau.fi/mautrix-meta/pkg/messagix/cookies"
	"go.mau.fi/mautrix-meta/pkg/messagix/table"
	"go.mau.fi/mautrix-meta/pkg/messagix/types"
)

func TestSequenceBumpAfterTypingSuspectsOpenWrite(t *testing.T) {
	typing := &table.LSTable{LSUpdateTypingIndicator: []*table.LSUpdateTypingIndicator{{ThreadKey: 1, SenderId: 2, IsTyping: true}}}
	rows := &table.LSTable{
		LSExecuteFirstBlockForSyncTransactionV4: []*table.LSExecuteFirstBlockForSyncTransactionV4{{DatabaseID: 1}},
		LSUpsertSequenceId:                      []*table.LSUpsertSequenceID{{LastAppliedMailboxSequenceId: 2}},
		LSUpsertMessage:                         []*table.LSUpsertMessage{{ThreadKey: 1}},
	}
	bump := &table.LSTable{
		LSExecuteFirstBlockForSyncTransactionV4: []*table.LSExecuteFirstBlockForSyncTransactionV4{{DatabaseID: 1}},
		LSUpsertSequenceId:                      []*table.LSUpsertSequenceID{{LastAppliedMailboxSequenceId: 1}},
	}
	tests := []struct {
		name      string
		openWrite bool
		before    []*table.LSTable
		after     []*table.LSTable
		want      bool
	}{
		{name: "typing then bump without rows", before: []*table.LSTable{typing}, want: true},
		{name: "rows arrive after bump", before: []*table.LSTable{typing}, after: []*table.LSTable{rows}},
		{name: "no typing", before: nil},
		{name: "rows after typing", before: []*table.LSTable{typing, rows}},
		{name: "open write already on", openWrite: true, before: []*table.LSTable{typing}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				cli := NewClient(&cookies.Cookies{Platform: types.Facebook}, zerolog.Nop(), &Config{})
				cli.configs.MessengerOpenWrite = tc.openWrite
				var got bool
				cli.SetEventHandler(func(ctx context.Context, evt any) {
					if _, ok := evt.(*OpenWriteSuspectedEvent); ok {
						got = true
					}
				})
				ctx := context.Background()
				for _, tbl := range tc.before {
					cli.trackMailboxActivity(tbl)
				}
				time.Sleep(time.Second)
				if !isSequenceOnlyMailboxTransaction(bump) {
					t.Fatal("bump isn't a sequence-only transaction")
				}
				cli.handleMailboxSequenceBump(ctx, bump)
				time.Sleep(time.Second)
				for _, tbl := range tc.after {
					cli.trackMailboxActivity(tbl)
				}
				time.Sleep(openWriteRowsWindow)
				synctest.Wait()
				if got != tc.want {
					t.Errorf("got event %t, want %t", got, tc.want)
				}
			})
		})
	}
}

func TestLoadStateRejectsStateOlderThanMaxAge(t *testing.T) {
	cli := NewClient(&cookies.Cookies{Platform: types.Facebook}, zerolog.Nop(), &Config{})
	state, err := json.Marshal(&dumpedState{Timestamp: time.Now().Add(-13 * time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	if err = cli.LoadState(state, 12*time.Hour); !errors.Is(err, ErrCachedStateTooOld) {
		t.Errorf("got %v, want %v", err, ErrCachedStateTooOld)
	}
}
