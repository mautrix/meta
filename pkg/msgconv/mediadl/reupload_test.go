package mediadl

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"maunium.net/go/mautrix"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/database"
	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/id"

	"go.mau.fi/mautrix-meta/pkg/messagix/table"
	"go.mau.fi/mautrix-meta/pkg/metaid"
)

type stubMatrixConnector struct {
	bridgev2.MatrixConnector
}

func (stubMatrixConnector) GenerateContentURI(_ context.Context, mediaID networkid.MediaID) (id.ContentURIString, error) {
	return id.ContentURIString("mxc://example.com/" + string(mediaID)), nil
}

func directMediaTestContext() context.Context {
	portal := &bridgev2.Portal{
		Portal: &database.Portal{
			PortalKey: networkid.PortalKey{Receiver: "100"},
		},
		Bridge: &bridgev2.Bridge{
			Matrix: stubMatrixConnector{},
		},
	}
	ctx := context.Background()
	ctx = context.WithValue(ctx, ContextKeyPortal, portal)
	ctx = context.WithValue(ctx, ContextKeyMsgID, networkid.MessageID("mid.123"))
	return ctx
}

func TestIsValidHTTPURLAndFirstValidHTTPURL(t *testing.T) {
	if !IsValidHTTPURL("https://cdn.example.com/a.jpg") {
		t.Fatal("expected https URL to be valid")
	}
	if !IsValidHTTPURL("http://cdn.example.com/a.jpg") {
		t.Fatal("expected http URL to be valid")
	}
	for _, invalid := range []string{"", "?ctp=123&oe=abc", "/relative/path.jpg", "ftp://cdn.example.com/a.jpg", "https://"} {
		if IsValidHTTPURL(invalid) {
			t.Fatalf("expected %q to be invalid", invalid)
		}
	}
	if got := FirstValidHTTPURL("?ctp=123", "", "https://cdn.example.com/preview.jpg"); got != "https://cdn.example.com/preview.jpg" {
		t.Fatalf("unexpected FirstValidHTTPURL result: %q", got)
	}
	if got := FirstValidHTTPURL("?ctp=123", ""); got != "" {
		t.Fatalf("expected empty FirstValidHTTPURL result, got %q", got)
	}
}

func TestReuploadFileToMatrixInvalidURLHandling(t *testing.T) {
	ctx := directMediaTestContext()

	_, err := ReuploadFileToMatrix(ctx, ReuploadParams{
		AttachmentType: table.AttachmentTypeImage,
		URL:            "",
		DirectMedia:    true,
		RefreshMeta:    &MediaRefreshMeta{AttachmentFBID: "12345"},
	})
	if !errors.Is(err, ErrURLNotFound) {
		t.Fatalf("expected ErrURLNotFound for empty URL, got %v", err)
	}

	_, err = ReuploadFileToMatrix(ctx, ReuploadParams{
		AttachmentType: table.AttachmentTypeImage,
		URL:            "?ctp=query-only",
		DirectMedia:    false,
		RefreshMeta:    &MediaRefreshMeta{AttachmentFBID: "12345"},
	})
	if !errors.Is(err, ErrInvalidURL) {
		t.Fatalf("expected ErrInvalidURL in non-direct-media mode, got %v", err)
	}

	_, err = ReuploadFileToMatrix(ctx, ReuploadParams{
		AttachmentType: table.AttachmentTypeSticker,
		URL:            "?ctp=query-only",
		DirectMedia:    true,
	})
	if !errors.Is(err, ErrInvalidURL) {
		t.Fatalf("expected ErrInvalidURL without refresh metadata, got %v", err)
	}

	part, err := ReuploadFileToMatrix(ctx, ReuploadParams{
		AttachmentType: table.AttachmentTypeImage,
		URL:            "?ctp=query-only",
		MimeType:       "image/jpeg",
		DirectMedia:    true,
		RefreshMeta:    &MediaRefreshMeta{AttachmentFBID: "12345"},
	})
	if err != nil {
		t.Fatalf("expected direct-media entry with refresh metadata, got error: %v", err)
	}
	if part.Content.URL == "" {
		t.Fatal("expected generated direct-media mxc URI")
	}
	if part.Content.Body == "." || part.Content.Body == "" {
		t.Fatalf("unexpected Content.Body for invalid URL: %q", part.Content.Body)
	}
	msgMeta := part.DBMetadata.(*metaid.MessageMetadata)
	var dmm DirectMediaMeta
	if err := json.Unmarshal(msgMeta.DirectMediaMeta, &dmm); err != nil {
		t.Fatalf("failed to unmarshal DirectMediaMeta: %v", err)
	}
	if dmm.URL != "?ctp=query-only" || dmm.AttachmentFBID != "12345" {
		t.Fatalf("unexpected DirectMediaMeta: %+v", dmm)
	}
}

func TestDownloadMediaAndWrapDirectMediaErrorInvalidURL(t *testing.T) {
	_, _, err := DownloadMedia(context.Background(), "image/jpeg", "?ctp=query-only", 1024)
	if !errors.Is(err, ErrInvalidURL) {
		t.Fatalf("expected ErrInvalidURL from DownloadMedia, got %v", err)
	}
	wrapped := WrapDirectMediaError(err)
	if !errors.Is(wrapped, mautrix.MNotFound) {
		t.Fatalf("expected MNotFound from WrapDirectMediaError(ErrInvalidURL), got %v", wrapped)
	}
}
