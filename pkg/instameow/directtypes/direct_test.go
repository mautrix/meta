// mautrix-meta - A Matrix-Facebook Messenger and Instagram DM puppeting bridge.
// Copyright (C) 2026 Tulir Asokan
//
// This program is free software: you can redistribute it and/or modify
// it under the terms of the GNU Affero General Public License as published by
// the Free Software Foundation, either version 3 of the License, or
// (at your option) any later version.
//
// This program is distributed in the hope that it will be useful,
// but WITHOUT ANY WARRANTY; without even the implied warranty of
// MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
// GNU Affero General Public License for more details.
//
// You should have received a copy of the GNU Affero General Public License
// along with this program.  If not, see <https://www.gnu.org/licenses/>.

package directtypes

import (
	"encoding/json"
	"maps"
	"slices"
	"testing"

	"go.mau.fi/mautrix-meta/pkg/instameow/slidetypes"
)

func TestParseInboxCursor(t *testing.T) {
	tests := []struct {
		name    string
		raw     string
		want    InboxCursor
		wantErr bool
	}{
		{
			name: "rest int thread id",
			raw:  `{"cursor_thread_v2_id":17840000000000002,"cursor_timestamp_seconds":1700000000,"cursor_relevancy_score":0}`,
			want: InboxCursor{ThreadV2ID: "17840000000000002", TimestampSeconds: 1700000000},
		},
		{
			name: "pando string thread id",
			raw:  `{"cursor_thread_v2_id":"17840000000000001","cursor_timestamp_seconds":1700000001,"cursor_relevancy_score":5}`,
			want: InboxCursor{ThreadV2ID: "17840000000000001", TimestampSeconds: 1700000001, RelevancyScore: 5},
		},
		{name: "non-numeric thread id", raw: `{"cursor_thread_v2_id":"abc","cursor_timestamp_seconds":1}`, wantErr: true},
		{name: "missing timestamp", raw: `{"cursor_thread_v2_id":1}`, wantErr: true},
		{name: "not json", raw: `MINCURSOR`, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ParseInboxCursor(tt.raw)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("expected error, got %+v", got)
				}
				return
			} else if err != nil {
				t.Fatal(err)
			} else if *got != tt.want {
				t.Fatalf("got %+v, want %+v", *got, tt.want)
			}
			roundTrip, err := ParseInboxCursor(got.String())
			if err != nil {
				t.Fatal(err)
			} else if *roundTrip != tt.want {
				t.Fatalf("round trip got %+v, want %+v", *roundTrip, tt.want)
			}
		})
	}
}

func TestThreadOlderCursor(t *testing.T) {
	tests := []struct {
		name   string
		thread Thread
		want   string
	}{
		{"has older", Thread{HasOlder: true, OldestCursor: "123"}, "123"},
		{"no older", Thread{HasOlder: false, OldestCursor: "123"}, ""},
		{"min cursor", Thread{HasOlder: true, OldestCursor: "MINCURSOR"}, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.thread.OlderCursor(); got != tt.want {
				t.Fatalf("got %q, want %q", got, tt.want)
			}
		})
	}
}

func pandoList(t *testing.T, startCursor string, hasPrevious bool, items ...string) *PandoMessageList {
	t.Helper()
	list := &PandoMessageList{PageInfo: PandoPageInfo{HasPreviousPage: hasPrevious, StartCursor: startCursor}}
	for _, item := range items {
		var edge PandoMessageEdge
		edge.Node.FullItemDict = item
		list.Edges = append(list.Edges, edge)
	}
	return list
}

func itemIDs(items []*Item) []string {
	ids := make([]string, len(items))
	for i, item := range items {
		ids[i] = item.ItemID
	}
	return ids
}

func TestPandoThreadParse(t *testing.T) {
	oldestFirst := []string{
		`{"item_id":"1","timestamp":1000000}`,
		`{"item_id":"2","timestamp":2000000}`,
		`{"item_id":"3","timestamp":2000000}`,
		`{"item_id":"4","timestamp":3000000}`,
	}
	tests := []struct {
		name       string
		list       *PandoMessageList
		wantIDs    []string
		wantCursor string
		wantErr    bool
	}{
		{
			name:       "oldest first becomes newest first",
			list:       pandoList(t, "1", true, oldestFirst...),
			wantIDs:    []string{"4", "3", "2", "1"},
			wantCursor: "1",
		},
		{
			name:    "min cursor ends paging",
			list:    pandoList(t, "MINCURSOR", true, oldestFirst[0]),
			wantIDs: []string{"1"},
		},
		{
			name:    "no previous page",
			list:    pandoList(t, "1", false, oldestFirst[0]),
			wantIDs: []string{"1"},
		},
		{name: "missing list", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			page, err := (&PandoThread{PaginatedMessageList: tt.list}).Parse()
			if tt.wantErr {
				if err == nil {
					t.Fatal("expected error")
				}
				return
			} else if err != nil {
				t.Fatal(err)
			}
			if got := itemIDs(page.Items); !slices.Equal(got, tt.wantIDs) {
				t.Fatalf("got order %v, want %v", got, tt.wantIDs)
			} else if page.OlderCursor != tt.wantCursor {
				t.Fatalf("got cursor %q, want %q", page.OlderCursor, tt.wantCursor)
			}
		})
	}
}

func TestInboxOrderNormalized(t *testing.T) {
	var rest InboxResponse
	err := json.Unmarshal([]byte(`{"seq_id":5,"inbox":{"threads":[{"thread_v2_id":"1","items":[
		{"item_id":"3","timestamp":3000000},{"item_id":"2","timestamp":2000000},{"item_id":"1","timestamp":1000000}
	]}]}}`), &rest)
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := rest.Parse()
	if err != nil {
		t.Fatal(err)
	} else if got := itemIDs(snapshot.Threads[0].Items); !slices.Equal(got, []string{"3", "2", "1"}) {
		t.Fatalf("rest order %v", got)
	}

	var pando PandoInbox
	pando.Threads.Edges = make([]PandoThreadEdge, 3)
	pando.Threads.Edges[0].Node.FullJSONThreadDict = `{"thread_v2_id":"old","last_activity_at":1000000,"items":[
		{"item_id":"6","timestamp":600000},{"item_id":"5","timestamp":500000}
	],"has_older":true,"oldest_cursor":"5"}`
	pando.Threads.Edges[1].Node.FullJSONThreadDict = `{"thread_v2_id":"new","last_activity_at":3000000}`
	pando.Threads.Edges[1].Node.PaginatedMessageList = pandoList(t, "1", true,
		`{"item_id":"1","timestamp":1000000}`, `{"item_id":"2","timestamp":2000000}`, `{"item_id":"3","timestamp":3000000}`)
	pando.Threads.Edges[2].Node.FullJSONThreadDict = `{"thread_v2_id":"mid","last_activity_at":2000000}`
	pando.Threads.Edges[2].Node.PaginatedMessageList = pandoList(t, "MINCURSOR", true, `{"item_id":"4","timestamp":2000000}`)
	page, err := pando.Parse()
	if err != nil {
		t.Fatal(err)
	}
	threadIDs := make([]string, len(page.Threads))
	for i, thread := range page.Threads {
		threadIDs[i] = thread.ThreadV2ID
	}
	if !slices.Equal(threadIDs, []string{"new", "mid", "old"}) {
		t.Fatalf("pando thread order %v", threadIDs)
	}
	if got := itemIDs(page.Threads[0].Items); !slices.Equal(got, []string{"3", "2", "1"}) {
		t.Fatalf("pando order %v", got)
	} else if page.Threads[0].OlderCursor() != "1" {
		t.Fatalf("pando cursor %q", page.Threads[0].OlderCursor())
	} else if page.Threads[1].OlderCursor() != "" {
		t.Fatalf("min cursor not cleared: %q", page.Threads[1].OlderCursor())
	} else if got := itemIDs(page.Threads[2].Items); !slices.Equal(got, []string{"6", "5"}) {
		t.Fatalf("thread dict items order %v", got)
	} else if page.Threads[2].OlderCursor() != "5" {
		t.Fatalf("thread dict cursor %q", page.Threads[2].OlderCursor())
	}
}

func parseItem(t *testing.T, raw string) *Item {
	t.Helper()
	var item Item
	if err := json.Unmarshal([]byte(raw), &item); err != nil {
		t.Fatal(err)
	}
	return &item
}

func TestItemToSlide(t *testing.T) {
	fbids := map[int64]int64{10: 1000, 20: 2000}
	tests := []struct {
		name  string
		raw   string
		check func(t *testing.T, msg *slidetypes.Message)
	}{
		{
			name: "text with mentions",
			raw: `{"item_id":"i1","message_id":"m1","user_id":10,"timestamp":1700000000123456,"item_type":"text","text":"@a @b",
				"mentioned_entities":[{"fbid":"2000","interop_user_type":0,"offset":0,"length":2},{"fbid":"3000","interop_user_type":1,"offset":3,"length":2}]}`,
			check: func(t *testing.T, msg *slidetypes.Message) {
				if msg.ID != "m1" || msg.IGItemID != "i1" || msg.SenderFBID != 1000 {
					t.Fatalf("bad ids: %+v", msg)
				} else if msg.TimestampMS.UnixMilli() != 1700000000123 {
					t.Fatalf("bad timestamp %d", msg.TimestampMS.UnixMilli())
				} else if text, ok := msg.Content.Content.(*slidetypes.MessageContentText); !ok || text.TextBody != "@a @b" {
					t.Fatalf("bad content %#v", msg.Content.Content)
				} else if len(msg.Mentions) != 1 || msg.Mentions[0].UserFBID != 2000 {
					t.Fatalf("bad mentions %+v", msg.Mentions)
				}
			},
		},
		{
			name: "reply and reaction from unknown users",
			raw: `{"item_id":"i2","message_id":"m2","user_id":10,"timestamp":1,"item_type":"text","text":"hi",
				"replied_to_message":{"message_id":"m0","user_id":99},
				"reactions":{"emojis":[{"sender_id":99,"emoji":"x","timestamp":1},{"sender_id":20,"emoji":"y","timestamp":2}]}}`,
			check: func(t *testing.T, msg *slidetypes.Message) {
				if msg.RepliedToMessageID != "m0" || msg.RepliedToMessage != nil {
					t.Fatalf("bad reply %q %+v", msg.RepliedToMessageID, msg.RepliedToMessage)
				} else if len(msg.Reactions) != 1 || msg.Reactions[0].SenderFBID != 2000 {
					t.Fatalf("bad reactions %+v", msg.Reactions)
				}
			},
		},
		{
			name: "image picks largest candidate",
			raw: `{"item_id":"i3","message_id":"m3","user_id":10,"item_type":"media","media":{"media_type":1,
				"image_versions2":{"candidates":[{"url":"small","width":10,"height":10},{"url":"big","width":20,"height":20}]}}}`,
			check: func(t *testing.T, msg *slidetypes.Message) {
				img, ok := msg.Content.Content.(*slidetypes.MessageContentImage)
				if !ok || len(img.Attachments) != 1 || img.Attachments[0].AttachmentCDNURL != "big" {
					t.Fatalf("bad content %#v", msg.Content.Content)
				}
			},
		},
		{
			name: "video",
			raw: `{"item_id":"i4","message_id":"m4","user_id":10,"item_type":"media","media":{"media_type":2,
				"video_versions":[{"url":"vid","width":1,"height":1}]}}`,
			check: func(t *testing.T, msg *slidetypes.Message) {
				vid, ok := msg.Content.Content.(*slidetypes.MessageContentVideo)
				if !ok || len(vid.Videos) != 1 || vid.Videos[0].AttachmentCDNURL != "vid" {
					t.Fatalf("bad content %#v", msg.Content.Content)
				}
			},
		},
		{
			name: "story share keeps eyebrow",
			raw: `{"item_id":"i5","message_id":"m5","user_id":10,"item_type":"xma_story_share","auxiliary_text":"Replied to your story",
				"original_media_igid":5,"xma_story_share":[{"target_url":"https://example.com/s"}]}`,
			check: func(t *testing.T, msg *slidetypes.Message) {
				xma, ok := msg.Content.Content.(*slidetypes.MessageContentXMA)
				if !ok || xma.XMA.EyebrowText != "Replied to your story" || xma.XMA.TargetID != "" {
					t.Fatalf("bad content %#v", msg.Content.Content)
				}
			},
		},
		{
			name: "clip sets target id",
			raw: `{"item_id":"i6","message_id":"m6","user_id":10,"item_type":"xma_clip","auxiliary_text":"ignored",
				"original_media_igid":6,"xma_clip":[{"target_url":"https://example.com/c"}]}`,
			check: func(t *testing.T, msg *slidetypes.Message) {
				xma, ok := msg.Content.Content.(*slidetypes.MessageContentXMA)
				if !ok || xma.XMA.EyebrowText != "" || xma.XMA.TargetID != "6" {
					t.Fatalf("bad content %#v", msg.Content.Content)
				}
			},
		},
		{
			name: "generic xma multi photo",
			raw: `{"item_id":"i7","message_id":"m7","user_id":10,"item_type":"generic_xma","generic_xma":[
				{"xma_layout_type":9,"preview_url":"a"},{"xma_layout_type":9,"preview_url":"b"}]}`,
			check: func(t *testing.T, msg *slidetypes.Message) {
				multi, ok := msg.Content.Content.(*slidetypes.MessageContentMultiMedia)
				if !ok || len(multi.Attachments) != 2 || multi.Attachments[1].AttachmentCDNURL != "b" {
					t.Fatalf("bad content %#v", msg.Content.Content)
				}
			},
		},
		{
			name: "action log",
			raw:  `{"item_id":"i8","message_id":"m8","user_id":10,"item_type":"action_log","action_log":{"description":"liked a message"}}`,
			check: func(t *testing.T, msg *slidetypes.Message) {
				if _, ok := msg.Content.Content.(*slidetypes.MessageContentAdminText); !ok || msg.IGDSnippet != "liked a message" || msg.ContentType != "" {
					t.Fatalf("bad content %#v %q", msg.Content.Content, msg.ContentType)
				}
			},
		},
		{
			name: "video call",
			raw:  `{"item_id":"i9","message_id":"m9","user_id":10,"item_type":"video_call_event","video_call_event":{"description":"Video chat ended"}}`,
			check: func(t *testing.T, msg *slidetypes.Message) {
				if _, ok := msg.Content.Content.(*slidetypes.MessageContentAdminText); !ok || msg.ContentType != slidetypes.ContentTypeVideoCall {
					t.Fatalf("bad content %#v %q", msg.Content.Content, msg.ContentType)
				}
			},
		},
		{
			name: "unknown type keeps raw fields",
			raw:  `{"item_id":"i10","message_id":"m10","user_id":10,"item_type":"something_new","extra":"value"}`,
			check: func(t *testing.T, msg *slidetypes.Message) {
				unknown, ok := msg.Content.Content.(slidetypes.MessageContentUnknown)
				if !ok || unknown["item_type"] != "something_new" || unknown["extra"] != "value" {
					t.Fatalf("bad content %#v", msg.Content.Content)
				}
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.check(t, parseItem(t, tt.raw).ToSlide(fbids))
		})
	}
}

func TestRavenViewMode(t *testing.T) {
	tests := []struct {
		viewMode string
		video    bool
		want     slidetypes.RavenViewMode
	}{
		{"once", false, slidetypes.RavenViewModeViewOnce},
		{"", false, slidetypes.RavenViewModeViewOnce},
		{"replayable", true, slidetypes.RavenViewModeViewTwice},
		{"permanent", false, slidetypes.RavenViewModeKeepInChat},
		{"future_mode", false, slidetypes.RavenViewMode(-1)},
	}
	for _, tt := range tests {
		t.Run(tt.viewMode, func(t *testing.T) {
			mediaType := 1
			if tt.video {
				mediaType = 2
			}
			item := &Item{ItemType: "raven_media", MessageID: "m", VisualMedia: &VisualMedia{
				ViewMode: tt.viewMode,
				Media:    &Media{MediaType: mediaType, VideoVersions: []*Version{{URL: "v"}}},
			}}
			var got slidetypes.RavenViewMode
			switch content := item.ToSlide(nil).Content.Content.(type) {
			case *slidetypes.MessageContentRavenImage:
				if tt.video {
					t.Fatal("expected video")
				}
				got = content.ViewMode
			case *slidetypes.MessageContentRavenVideo:
				if !tt.video {
					t.Fatal("expected image")
				}
				got = content.ViewMode
			default:
				t.Fatalf("bad content %#v", content)
			}
			if got != tt.want {
				t.Fatalf("got %d, want %d", got, tt.want)
			}
		})
	}
}

func TestThreadReadReceipts(t *testing.T) {
	viewer := &User{PK: 10, InteropMessagingUserFBID: 1000}
	var thread Thread
	err := json.Unmarshal([]byte(`{"thread_v2_id":"1","messaging_thread_key":2000,"last_seen_at":{
		"10":{"created_at":"1700000000123456"},
		"20":{"created_at":"1700000000456999"},
		"30":{"created_at":"1700000000789000"}
	}}`), &thread)
	if err != nil {
		t.Fatal(err)
	}
	receipts := func(info *slidetypes.ThreadInfo) map[int64]int64 {
		got := make(map[int64]int64)
		for _, rr := range info.SlideReadReceipts {
			got[rr.ParticipantFBID] = rr.WatermarkTimestampMS.UnixMilli()
		}
		return got
	}
	got := receipts(thread.ToSlide(viewer, map[int64]int64{10: 1000, 20: 2000}))
	if !maps.Equal(got, map[int64]int64{1000: 1700000000123, 2000: 1700000000456}) {
		t.Fatalf("got %v", got)
	}
}
