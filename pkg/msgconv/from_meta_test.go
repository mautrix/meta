package msgconv

import (
	"context"
	"encoding/json"
	"testing"

	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/database"
	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/event"
	"maunium.net/go/mautrix/id"

	"go.mau.fi/mautrix-meta/pkg/messagix/table"
	"go.mau.fi/mautrix-meta/pkg/metaid"
	"go.mau.fi/mautrix-meta/pkg/msgconv/mediadl"
)

type stubMatrixConnector struct {
	bridgev2.MatrixConnector
}

func (stubMatrixConnector) GenerateContentURI(_ context.Context, mediaID networkid.MediaID) (id.ContentURIString, error) {
	return id.ContentURIString("mxc://example.com/" + string(mediaID)), nil
}

func testDirectMediaContext() context.Context {
	portal := &bridgev2.Portal{
		Portal: &database.Portal{
			PortalKey: networkid.PortalKey{Receiver: "100"},
		},
		Bridge: &bridgev2.Bridge{
			Matrix: stubMatrixConnector{},
		},
	}
	ctx := context.Background()
	ctx = context.WithValue(ctx, mediadl.ContextKeyPortal, portal)
	ctx = context.WithValue(ctx, mediadl.ContextKeyMsgID, networkid.MessageID("mid.123"))
	return ctx
}

func decodeDirectMediaMeta(t *testing.T, part *bridgev2.ConvertedMessagePart) mediadl.DirectMediaMeta {
	t.Helper()
	meta, ok := part.DBMetadata.(*metaid.MessageMetadata)
	if !ok || meta == nil || meta.DirectMediaMeta == nil {
		t.Fatalf("expected DirectMediaMeta on part, got %#v", part.DBMetadata)
	}
	var dmm mediadl.DirectMediaMeta
	if err := json.Unmarshal(meta.DirectMediaMeta, &dmm); err != nil {
		t.Fatalf("failed to unmarshal DirectMediaMeta: %v", err)
	}
	return dmm
}

func TestBlobAttachmentInvalidPrimaryHandling(t *testing.T) {
	ctx := testDirectMediaContext()

	t.Run("falls back to valid preview", func(t *testing.T) {
		mc := &MessageConverter{DirectMedia: true}
		part := mc.blobAttachmentToMatrix(ctx, &table.LSInsertBlobAttachment{
			AttachmentType: table.AttachmentTypeImage,
			AttachmentFbid: "fbid-1",
			PlayableUrl:    "?ctp=broken",
			PreviewUrl:     "https://cdn.example.com/preview.jpg",
		}, 0)
		if part.Content.MsgType != event.MsgImage {
			t.Fatalf("expected m.image, got %s", part.Content.MsgType)
		}
		if dmm := decodeDirectMediaMeta(t, part); dmm.URL != "https://cdn.example.com/preview.jpg" {
			t.Fatalf("expected preview URL, got %q", dmm.URL)
		}
	})

	t.Run("direct-media preserves refreshable entry when preview empty", func(t *testing.T) {
		mc := &MessageConverter{DirectMedia: true}
		part := mc.blobAttachmentToMatrix(ctx, &table.LSInsertBlobAttachment{
			AttachmentType:      table.AttachmentTypeVideo,
			AttachmentFbid:      "fbid-2",
			PlayableUrl:         "?ctp=broken",
			PlayableUrlMimeType: "video/mp4",
		}, 0)
		if part.Content.MsgType != event.MsgVideo {
			t.Fatalf("expected m.video, got %s (%s)", part.Content.MsgType, part.Content.Body)
		}
		dmm := decodeDirectMediaMeta(t, part)
		if dmm.URL != "?ctp=broken" || dmm.AttachmentFBID != "fbid-2" || dmm.MimeType != "video/mp4" {
			t.Fatalf("unexpected DirectMediaMeta: %+v", dmm)
		}
	})

	t.Run("non-direct-media avoids misleading unrecognized notice for invalid URL", func(t *testing.T) {
		mc := &MessageConverter{DirectMedia: false}
		part := mc.blobAttachmentToMatrix(ctx, &table.LSInsertBlobAttachment{
			AttachmentType: table.AttachmentTypeImage,
			AttachmentFbid: "fbid-3",
			PlayableUrl:    "?ctp=broken",
		}, 0)
		if part.Content.Body != "Failed to transfer attachment" {
			t.Fatalf("expected transfer failure notice, got %q", part.Content.Body)
		}
	})

	t.Run("empty URLs still report unrecognized notice", func(t *testing.T) {
		mc := &MessageConverter{DirectMedia: true}
		part := mc.blobAttachmentToMatrix(ctx, &table.LSInsertBlobAttachment{
			AttachmentType: table.AttachmentTypeImage,
			AttachmentFbid: "fbid-4",
		}, 0)
		if part.Content.Body != "Unrecognized blob attachment type" {
			t.Fatalf("expected unrecognized notice, got %q", part.Content.Body)
		}
	})
}

func TestStickerToMatrixInvalidPrimaryFallsBackToPreview(t *testing.T) {
	ctx := testDirectMediaContext()
	mc := &MessageConverter{DirectMedia: true}

	part := mc.stickerToMatrix(ctx, &table.LSInsertStickerAttachment{
		PlayableUrl:        "?ctp=broken",
		PreviewUrl:         "https://cdn.example.com/sticker.webp",
		PreviewUrlMimeType: "image/webp",
	})
	if part.Type != event.EventSticker {
		t.Fatalf("expected m.sticker, got %s", part.Type)
	}
	if dmm := decodeDirectMediaMeta(t, part); dmm.URL != "https://cdn.example.com/sticker.webp" {
		t.Fatalf("expected preview URL, got %q", dmm.URL)
	}

	notice := mc.stickerToMatrix(ctx, &table.LSInsertStickerAttachment{
		PlayableUrl: "?ctp=broken",
	})
	if notice.Content.Body != "Failed to transfer attachment" {
		t.Fatalf("expected transfer failure notice for unrefreshable broken sticker URL, got %q", notice.Content.Body)
	}
}

func TestXMAItemsToMatrixFallsBackAcrossCandidates(t *testing.T) {
	ctx := testDirectMediaContext()
	mc := &MessageConverter{DirectMedia: true}

	parts := mc.xmaItemsToMatrix(ctx, []*table.LSInsertAttachmentItem{
		{
			AttachmentFbid:  "xma-1",
			AttachmentIndex: 0,
			TitleText:       "Card 1",
			PreviewUrl:      "?ctp=broken",
			ImageUrl:        "https://cdn.example.com/image.jpg",
		},
		{
			AttachmentFbid:      "xma-2",
			AttachmentIndex:     1,
			TitleText:           "Card 2",
			PreviewUrl:          "?ctp=broken1",
			ImageUrl:            "?ctp=broken2",
			PlayableUrl:         "https://cdn.example.com/file.mp4",
			PlayableUrlMimeType: "video/mp4",
		},
		{
			AttachmentFbid:  "xma-3",
			AttachmentIndex: 2,
			TitleText:       "Text Only Fallback",
			PreviewUrl:      "?ctp=broken",
		},
	}, "")

	if len(parts) != 3 {
		t.Fatalf("expected 3 parts, got %d", len(parts))
	}
	if dmm := decodeDirectMediaMeta(t, parts[0]); dmm.URL != "https://cdn.example.com/image.jpg" {
		t.Fatalf("expected ImageUrl fallback, got %q", dmm.URL)
	}
	if dmm := decodeDirectMediaMeta(t, parts[1]); dmm.URL != "https://cdn.example.com/file.mp4" {
		t.Fatalf("expected PlayableUrl fallback, got %q", dmm.URL)
	}
	if parts[2].Content.MsgType != event.MsgText || parts[2].Content.Body != "Text Only Fallback" {
		t.Fatalf("expected text fallback for card with no valid URLs, got %+v", parts[2].Content)
	}
}
