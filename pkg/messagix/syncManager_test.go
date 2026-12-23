package messagix

import (
	"context"
	"testing"

	"github.com/rs/zerolog"

	"go.mau.fi/mautrix-meta/pkg/messagix/httpclient"
	"go.mau.fi/mautrix-meta/pkg/messagix/socket"
	"go.mau.fi/mautrix-meta/pkg/messagix/table"
)

func newTestClientForThreadPagination() *Client {
	c := &Client{
		Logger:  zerolog.Nop(),
		configs: &httpclient.Configs{},
	}
	c.syncManager = c.newSyncManager()
	return c
}

func TestUpdateThreadRangesIgnoresNonInboxFolders(t *testing.T) {
	c := newTestClientForThreadPagination()
	sm := c.syncManager

	// Non-inbox folders (e.g. pending=-1, marketplace=-12) must not overwrite
	// the inbox cursor or advance the generation counter.
	err := sm.updateThreadRanges([]*table.LSUpsertSyncGroupThreadsRange{
		{
			SyncGroup:                  95,
			ParentThreadKey:            0,
			MinThreadKey:               1001,
			MinLastActivityTimestampMS: 1797400000000,
			HasMoreBefore:              true,
		},
		{
			SyncGroup:                  95,
			ParentThreadKey:            -1,
			MinThreadKey:               2002,
			MinLastActivityTimestampMS: 1752586148000,
			HasMoreBefore:              true,
		},
		{
			SyncGroup:                  95,
			ParentThreadKey:            -12,
			MinThreadKey:               3003,
			MinLastActivityTimestampMS: 1700000000000,
			HasMoreBefore:              true,
		},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	ks := sm.getSyncGroupKeyStore(95)
	if ks.ParentThreadKey != 0 {
		t.Fatalf("expected ParentThreadKey=0, got %d", ks.ParentThreadKey)
	}
	if ks.MinThreadKey != 1001 {
		t.Fatalf("expected MinThreadKey=1001, got %d", ks.MinThreadKey)
	}
	if ks.MinLastActivityTimestampMs != 1797400000000 {
		t.Fatalf("expected MinLastActivityTimestampMs=1797400000000, got %d", ks.MinLastActivityTimestampMs)
	}
	if !ks.HasMoreBefore {
		t.Fatalf("expected HasMoreBefore=true")
	}
	if gen := c.ThreadRangeGeneration(95); gen != 1 {
		t.Fatalf("expected threadRangeGen=1 (only inbox update), got %d", gen)
	}

	// Non-inbox HasMoreBefore=false must not terminate inbox pagination.
	err = sm.updateThreadRanges([]*table.LSUpsertSyncGroupThreadsRange{
		{
			SyncGroup:       95,
			ParentThreadKey: -1,
			HasMoreBefore:   false,
		},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !ks.HasMoreBefore {
		t.Fatalf("expected HasMoreBefore to remain true after non-inbox completion")
	}
	if gen := c.ThreadRangeGeneration(95); gen != 1 {
		t.Fatalf("expected threadRangeGen=1, got %d", gen)
	}

	// Inbox HasMoreBefore=false must terminate pagination and advance generation.
	err = sm.updateThreadRanges([]*table.LSUpsertSyncGroupThreadsRange{
		{
			SyncGroup:       95,
			ParentThreadKey: 0,
			HasMoreBefore:   false,
		},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if ks.HasMoreBefore {
		t.Fatalf("expected HasMoreBefore=false after inbox completion")
	}
	if gen := c.ThreadRangeGeneration(95); gen != 2 {
		t.Fatalf("expected threadRangeGen=2, got %d", gen)
	}
}

func TestBuildInitialThreadFetchTasksDoesNotReuseSyncGroup1CursorForE2EE(t *testing.T) {
	c := newTestClientForThreadPagination()

	// Simulate an account whose SyncGroup 1 (open/non-E2EE) threads are old
	// (e.g. mid-2025) while SyncGroup 95 (E2EE) has not been populated yet.
	c.configs.ParentThreadKeys = []int64{-1}
	c.syncManager.keyStore[1] = &socket.KeyStoreData{
		ParentThreadKey:            0,
		MinThreadKey:               1228212824,
		MinLastActivityTimestampMs: 1752586148000,
		HasMoreBefore:              true,
	}

	tasks := c.buildInitialThreadFetchTasks(context.Background())

	var sawSG95InboxHead bool
	var sawSG1Cursor bool
	for _, task := range tasks {
		if task.SyncGroup == 95 {
			if task.ReferenceActivityTimestamp == 1752586148000 || task.ReferenceThreadKey == 1228212824 {
				t.Fatalf("SyncGroup 95 task reused SyncGroup 1 cursor: %+v", task)
			}
			if task.ParentThreadKey == 0 && task.ReferenceThreadKey == 0 && task.ReferenceActivityTimestamp == 9999999999999 {
				sawSG95InboxHead = true
			}
		}
		if task.SyncGroup == 1 && task.ParentThreadKey == 0 && task.ReferenceThreadKey == 1228212824 && task.ReferenceActivityTimestamp == 1752586148000 {
			sawSG1Cursor = true
		}
	}
	if !sawSG95InboxHead {
		t.Fatalf("expected initial SyncGroup 95 fetch for inbox (ParentThreadKey=0) from head")
	}
	if !sawSG1Cursor {
		t.Fatalf("expected SyncGroup 1 continuation task from keyStore[1]")
	}
}

func TestBuildInitialThreadFetchTasksUsesSyncGroup95OwnCursor(t *testing.T) {
	c := newTestClientForThreadPagination()
	c.configs.ParentThreadKeys = []int64{0, -1}
	c.syncManager.keyStore[95] = &socket.KeyStoreData{
		ParentThreadKey:            0,
		MinThreadKey:               999888,
		MinLastActivityTimestampMs: 1797450000000,
		HasMoreBefore:              true,
	}

	tasks := c.buildInitialThreadFetchTasks(context.Background())

	var sawSG95Cursor bool
	for _, task := range tasks {
		if task.SyncGroup == 95 && task.ParentThreadKey == 0 && task.ReferenceThreadKey == 999888 && task.ReferenceActivityTimestamp == 1797450000000 {
			sawSG95Cursor = true
		}
	}
	if !sawSG95Cursor {
		t.Fatalf("expected SyncGroup 95 continuation task from keyStore[95]")
	}
}
