package igconv

import (
	"context"
	"encoding/json"
	"testing"

	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/database"
	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/event"
	"maunium.net/go/mautrix/id"

	"go.mau.fi/mautrix-meta/pkg/instameow/slidetypes"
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

func TestAnimatedMediaReuploadParamsFallsBackOnInvalidURLs(t *testing.T) {
	mc := &MessageConverter{}

	p := mc.animatedMediaReuploadParams(&slidetypes.AnimatedAttachment{
		AttachmentWebpURL: "?ctp=broken",
		AttachmentMP4URL:  "https://cdn.example.com/anim.mp4",
		PreviewCDNURL:     "https://cdn.example.com/preview.jpg",
	})
	if p.URL != "https://cdn.example.com/anim.mp4" || p.AttachmentType != table.AttachmentTypeAnimatedImage {
		t.Fatalf("expected MP4 fallback, got %+v", p)
	}

	p = mc.animatedMediaReuploadParams(&slidetypes.AnimatedAttachment{
		AttachmentWebpURL: "?ctp=broken1",
		AttachmentMP4URL:  "?ctp=broken2",
		PreviewCDNURL:     "https://cdn.example.com/preview.jpg",
	})
	if p.URL != "https://cdn.example.com/preview.jpg" || p.AttachmentType != table.AttachmentTypeImage {
		t.Fatalf("expected preview fallback, got %+v", p)
	}

	p = mc.animatedMediaReuploadParams(&slidetypes.AnimatedAttachment{
		AttachmentWebpURL: "https://cdn.example.com/sticker.webp",
		AttachmentMP4URL:  "?ctp=broken",
	})
	if p.URL != "https://cdn.example.com/sticker.webp" || p.AttachmentType != table.AttachmentTypeSticker {
		t.Fatalf("expected WebP sticker when MP4 is invalid, got %+v", p)
	}
}

func TestWrapMediaInvalidURLDirectMediaAndNotice(t *testing.T) {
	ctx := testDirectMediaContext()

	t.Run("direct-media keeps refreshable entry for invalid CDN URL", func(t *testing.T) {
		mc := &MessageConverter{DirectMedia: true}
		params := mc.attachmentReuploadParams(&slidetypes.Attachment{
			AttachmentFBID:   "att-1",
			AttachmentCDNURL: "?ctp=broken",
		}, table.AttachmentTypeImage)
		part := mc.wrapMedia(ctx, "image", 0, params)
		if part.Content.MsgType != event.MsgImage {
			t.Fatalf("expected m.image, got %s (%s)", part.Content.MsgType, part.Content.Body)
		}
		var dmm mediadl.DirectMediaMeta
		if err := json.Unmarshal(part.DBMetadata.(*metaid.MessageMetadata).DirectMediaMeta, &dmm); err != nil {
			t.Fatalf("failed to unmarshal DirectMediaMeta: %v", err)
		}
		if dmm.URL != "?ctp=broken" || dmm.AttachmentFBID != "att-1" {
			t.Fatalf("unexpected DirectMediaMeta: %+v", dmm)
		}
	})

	t.Run("non-direct-media returns transfer failure notice for invalid URL", func(t *testing.T) {
		mc := &MessageConverter{DirectMedia: false}
		params := mc.attachmentReuploadParams(&slidetypes.Attachment{
			AttachmentFBID:   "att-2",
			AttachmentCDNURL: "?ctp=broken",
		}, table.AttachmentTypeImage)
		part := mc.wrapMedia(ctx, "image", 0, params)
		if part.Content.Body != "Failed to transfer attachment" {
			t.Fatalf("expected transfer failure notice, got %q", part.Content.Body)
		}
	})
}

func TestWrapXMAPreviewImageFallsBackAndSkipsInvalid(t *testing.T) {
	ctx := testDirectMediaContext()
	mc := &MessageConverter{DirectMedia: true}

	part := mc.wrapXMAPreviewImage(ctx, &slidetypes.XMAContent{
		PreviewImage:    &slidetypes.XMAPreviewImage{URL: "?ctp=broken"},
		XMAPreviewImage: &slidetypes.XMAPreviewImage{URL: "https://cdn.example.com/xma.jpg"},
	})
	if part == nil || part.Content.MsgType != event.MsgImage {
		t.Fatalf("expected fallback to XMAPreviewImage, got %#v", part)
	}

	if got := mc.wrapXMAPreviewImage(ctx, &slidetypes.XMAContent{
		PreviewImage: &slidetypes.XMAPreviewImage{URL: "?ctp=broken"},
	}); got != nil {
		t.Fatalf("expected nil when no preview image has a valid URL, got %#v", got)
	}
}
