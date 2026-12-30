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

package igconv

import (
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"net/url"
	"path"
	"regexp"
	"strconv"
	"strings"

	"github.com/rs/zerolog"
	"go.mau.fi/util/ptr"
	"go.mau.fi/util/shape"
	"maunium.net/go/mautrix"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/database"
	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/event"
	"maunium.net/go/mautrix/format"

	"go.mau.fi/mautrix-meta/pkg/instameow"
	"go.mau.fi/mautrix-meta/pkg/instameow/slidetypes"
	"go.mau.fi/mautrix-meta/pkg/messagix/responses"
	"go.mau.fi/mautrix-meta/pkg/messagix/table"
	"go.mau.fi/mautrix-meta/pkg/metaid"
	"go.mau.fi/mautrix-meta/pkg/msgconv/mediadl"
)

func xmaPreviewImage(xma *slidetypes.XMAContent) *slidetypes.XMAPreviewImage {
	if xma == nil {
		return nil
	}
	part := cmp.Or(xma.PreviewImage, xma.XMAPreviewImage)
	if part == nil || part.URL == "" {
		return nil
	}
	return part
}

func isNoteXMA(msg *slidetypes.Message, xma *slidetypes.XMAContent) bool {
	if xma == nil {
		return false
	}
	return xma.Typename == "SlideMessageNoteXMA" ||
		msg.ContentType == "INSTAGRAM_MESSAGING_NOTE_XMA" ||
		msg.ContentType == "INSTAGRAM_MESSAGING_MEDIA_NOTE"
}

func shouldSplitXMA(msg *slidetypes.Message, xma *slidetypes.XMAContent) bool {
	if xma == nil {
		return false
	}
	if xma.TargetID != "" || xma.Typename == "SlideMessageLayeredXMA" {
		return true
	}
	return msg.ContentType == "INSTAGRAM_MESSAGING_MEDIA_NOTE" && xma.IsQuoted && xmaPreviewImage(xma) != nil
}

func xmaEyebrowText(msg *slidetypes.Message, xma *slidetypes.XMAContent, client *instameow.Client) string {
	if xma == nil {
		return ""
	}
	if xma.EyebrowText != "" {
		return xma.EyebrowText
	}
	if isNoteXMA(msg, xma) && xma.Typename != "SlideMessageExpiredPlaceholderXMA" {
		if client != nil && client.GetOwnFBID() != 0 && msg.SenderFBID == client.GetOwnFBID() {
			return "You replied to their note"
		}
		return "Replied to your note"
	}
	return ""
}

func prependXMAQuote(content *event.MessageEventContent, msg *slidetypes.Message, xma *slidetypes.XMAContent, client *instameow.Client) {
	if xma == nil {
		return
	}
	isActiveNote := xma.Typename == "SlideMessageNoteXMA" ||
		(msg.ContentType == "INSTAGRAM_MESSAGING_NOTE_XMA" && xma.Typename != "SlideMessageExpiredPlaceholderXMA")
	var quoteLines []string
	if eyebrow := xmaEyebrowText(msg, xma, client); eyebrow != "" {
		quoteLines = append(quoteLines, eyebrow)
	}
	if isActiveNote {
		switch {
		case xma.TitleText != "" && xma.SubtitleText != "":
			quoteLines = append(quoteLines, fmt.Sprintf("%s - %s", xma.TitleText, xma.SubtitleText))
		case xma.TitleText != "":
			quoteLines = append(quoteLines, xma.TitleText)
		case xma.SubtitleText != "":
			quoteLines = append(quoteLines, xma.SubtitleText)
		}
		if xma.CaptionBodyText != "" {
			quoteLines = append(quoteLines, xma.CaptionBodyText)
		}
	}
	if len(quoteLines) == 0 {
		return
	}
	quotePlain := strings.Join(quoteLines, "\n")
	content.EnsureHasHTML()
	content.Body = fmt.Sprintf("> %s\n\n%s", strings.ReplaceAll(quotePlain, "\n", "\n> "), content.Body)
	content.FormattedBody = fmt.Sprintf("<blockquote>%s</blockquote>%s", event.TextToHTML(quotePlain), content.FormattedBody)
}

func (mc *MessageConverter) wrapXMAPreviewImage(ctx context.Context, xma *slidetypes.XMAContent) *bridgev2.ConvertedMessagePart {
	part := xmaPreviewImage(xma)
	if part == nil {
		return nil
	}
	return mc.wrapMedia(ctx, "xma preview image", 0, mediadl.ReuploadParams{
		AttachmentType: table.AttachmentTypeImage,
		URL:            part.URL,
		PreviewWidth:   part.Width,
		PreviewHeight:  part.Height,
	})
}

func (mc *MessageConverter) wrapXMACaption(ctx context.Context, msg *slidetypes.Message, xma *slidetypes.XMAContent, client *instameow.Client) *event.MessageEventContent {
	var captionHTML string
	if eyebrow := xmaEyebrowText(msg, xma, client); eyebrow != "" {
		captionHTML += fmt.Sprintf("<blockquote>%s</blockquote>", html.EscapeString(eyebrow))
	}
	if xma.TitleText != "" {
		title := xma.TitleText
		if titleRunes := []rune(title); len(titleRunes) > 110 {
			title = string(titleRunes[:100]) + "…"
		}
		captionHTML += fmt.Sprintf("<strong>%s</strong>", html.EscapeString(title))
	}
	if xma.SubtitleText != "" {
		if xma.TitleText != "" {
			captionHTML += "<br>"
		}
		captionHTML += html.EscapeString(xma.SubtitleText)
	}
	if xma.CaptionBodyText != "" {
		captionHTML += fmt.Sprintf("<p>%s</p>", event.TextToHTML(xma.CaptionBodyText))
	}

	targetURL, err := url.Parse(xma.TargetURL)
	if err == nil {
		targetURL = unwrapLinkShim(targetURL)
	}
	if err != nil {
		zerolog.Ctx(ctx).Warn().Err(err).Str("url", xma.TargetURL).Msg("Failed to parse XMA target URL")
	} else if (targetURL.Scheme == "https" || targetURL.Scheme == "http") && targetURL.Host != "" {
		fullTargetURL := targetURL.String()
		targetURL.RawQuery = ""
		captionHTML += fmt.Sprintf(`<p><a href="%s">%s</a></p>`, html.EscapeString(fullTargetURL), html.EscapeString(targetURL.String()))
	}
	if captionHTML == "" {
		return nil
	}
	captionHTML += xmaCTAButtonsHTML(xma.CTAButtons)
	return ptr.Ptr(format.HTMLToContent(captionHTML))
}

func unwrapLinkShim(u *url.URL) *url.URL {
	for range 3 {
		host := strings.ToLower(u.Host)
		var raw string
		switch {
		case u.Scheme == "fbrpc" && (host == "nativethirdparty" || (host == "facebook" && (u.Path == "/nativethirdparty" || strings.HasPrefix(u.Path, "/nativethirdparty/")))):
			raw = u.Query().Get("target_url")
		case (u.Scheme == "http" || u.Scheme == "https") && (host == "l.facebook.com" || host == "l.instagram.com"):
			raw = u.Query().Get("u")
		default:
			return u
		}
		target, err := url.Parse(raw)
		if err != nil || (target.Scheme != "http" && target.Scheme != "https") || target.Host == "" {
			return u
		}
		u = target
	}
	if u.Scheme == "instagram" && u.Host == "whatsapp" {
		if realURL, err := url.Parse(u.Query().Get("url")); err == nil && realURL.String() != "" {
			u = realURL
		}
	}
	if u.Scheme == "whatsapp" {
		return &url.URL{Scheme: "https", Host: "api.whatsapp.com", Path: "/" + u.Host + u.Path, RawQuery: u.RawQuery}
	}
	return u
}

func xmaCTAButtonsHTML(ctas []*slidetypes.CTAButton) string {
	var links, buttons []string
	for _, cta := range ctas {
		if cta == nil || cta.Title == "" {
			continue
		}
		actionURL, err := url.Parse(cta.ActionURL)
		if err == nil {
			actionURL = unwrapLinkShim(actionURL)
		}
		if err == nil && (actionURL.Scheme == "https" || actionURL.Scheme == "http") && actionURL.Host != "" {
			links = append(links, fmt.Sprintf(`<a href="%s">%s</a>`, html.EscapeString(actionURL.String()), html.EscapeString(cta.Title)))
		} else {
			buttons = append(buttons, html.EscapeString(cta.Title))
		}
	}
	var out string
	if len(links) > 0 {
		out += fmt.Sprintf("<p>%s</p>", strings.Join(links, " - "))
	}
	if len(buttons) > 0 {
		out += fmt.Sprintf("<p>%s<br>Use the Instagram app to click buttons</p>", strings.Join(buttons, " - "))
	}
	return out
}

func wrapXMAHeaderCard(xma *slidetypes.XMAContent) *event.MessageEventContent {
	if xma.HeaderTitleText == "" && xma.HeaderSubtitleText == "" {
		return nil
	}
	var cardHTML string
	if xma.HeaderTitleText != "" {
		cardHTML += fmt.Sprintf("<strong>%s</strong>", html.EscapeString(xma.HeaderTitleText))
	}
	if xma.HeaderSubtitleText != "" {
		if cardHTML != "" {
			cardHTML += "<br>"
		}
		cardHTML += html.EscapeString(xma.HeaderSubtitleText)
	}
	cardHTML = "<p>" + cardHTML + "</p>" + xmaCTAButtonsHTML(xma.CTAButtons)
	return ptr.Ptr(format.HTMLToContent(cardHTML))
}

func xmaLooksLikeWhatsAppButton(xma *slidetypes.XMAContent) bool {
	return xma != nil && len(xma.CTAButtons) == 1 && strings.HasPrefix(xma.CTAButtons[0].ActionURL, "https://api.whatsapp.com/send")
}

func (mc *MessageConverter) wrapXMA(ctx context.Context, msg *slidetypes.Message, xma *slidetypes.XMAContent, client *instameow.Client) *bridgev2.ConvertedMessagePart {
	if xma == nil {
		return nil
	}
	previewPart := mc.wrapXMAPreviewImage(ctx, xma)
	captionPart := mc.wrapXMACaption(ctx, msg, xma, client)
	if previewPart != nil && captionPart == nil {
		if buttonsHTML := xmaCTAButtonsHTML(xma.CTAButtons); buttonsHTML != "" {
			captionPart = ptr.Ptr(format.HTMLToContent(buttonsHTML))
		}
	}
	if previewPart == nil && captionPart == nil {
		captionPart = wrapXMAHeaderCard(xma)
	}
	if previewPart == nil {
		if captionPart == nil {
			return nil
		}
		part := &bridgev2.ConvertedMessagePart{
			Type:    event.EventMessage,
			Content: captionPart,
		}
		if xma.TitleText != "" {
			part.Extra = map[string]any{"com.beeper.meta.full_post_title": xma.TitleText}
		}
		return part
	} else if captionPart != nil {
		previewPart.Content.EnsureHasHTML()
		previewPart.Content.Body = captionPart.Body
		previewPart.Content.Format = captionPart.Format
		previewPart.Content.FormattedBody = captionPart.FormattedBody
	}
	ctx = context.WithValue(ctx, mediadl.ContextKeyPartID, networkid.PartID(""))
	return mc.fetchXMA(ctx, xma, previewPart)
}

func isNumeric(str string) bool {
	for i := 0; i < len(str); i++ {
		if str[i] < '0' || str[i] > '9' {
			return false
		}
	}
	return len(str) > 0
}

type UnresolvedMediaContent struct {
	Kind      string                     `json:"kind"`
	MediaType string                     `json:"media_type,omitempty"`
	Base      *event.MessageEventContent `json:"fi.mau.instagram.base_part,omitempty"`
	FullTitle string                     `json:"fi.mau.instagram.full_title,omitempty"`
}

func filterUnresolvedMediaContent(content *event.MessageEventContent) *event.MessageEventContent {
	if content == nil {
		return nil
	}
	return &event.MessageEventContent{
		MsgType:       content.MsgType,
		Body:          content.Body,
		FormattedBody: content.FormattedBody,
		URL:           content.URL,
		Info:          content.Info,
		File:          content.File,
	}
}

func (mc *MessageConverter) fetchXMA(ctx context.Context, xma *slidetypes.XMAContent, basePart *bridgev2.ConvertedMessagePart) *bridgev2.ConvertedMessagePart {
	if basePart.Extra == nil {
		basePart.Extra = make(map[string]any)
	}
	targetID, _ := strconv.ParseInt(xma.TargetID, 10, 64)
	targetURL, _ := url.Parse(xma.TargetURL)
	if targetURL != nil {
		targetURL = unwrapLinkShim(targetURL)
	}
	if targetURL != nil && (targetURL.Scheme == "https" || targetURL.Scheme == "http") && targetURL.Host != "" {
		basePart.Extra["external_url"] = targetURL.String()
	}
	if xma.TitleText != "" {
		basePart.Extra["com.beeper.meta.full_post_title"] = xma.TitleText
	}
	if targetURL == nil {
		basePart.Extra["fi.mau.instagram.xma_fetch_status"] = "unrecognized url"
		return basePart
	}
	host := strings.ToLower(targetURL.Hostname())
	isStory := (host == "instagram.com" || strings.HasSuffix(host, ".instagram.com")) &&
		strings.HasPrefix(targetURL.Path, "/stories/") && isNumeric(path.Base(targetURL.Path))
	isMedia := targetID != 0
	if !isStory && !isMedia {
		zerolog.Ctx(ctx).Debug().
			Str("xma_typename", xma.Typename).
			Str("target_id", xma.TargetID).
			Str("target_url", xma.TargetURL).
			Str("preview_layout_type", xma.PreviewLayoutType).
			Strs("unrecognized_fields", shape.Keys(xma.Unrecognized)).
			Msg("XMA target isn't a fetchable post or story")
		basePart.Extra["fi.mau.instagram.xma_fetch_status"] = "unrecognized type"
		return basePart
	}
	if basePart.DBMetadata == nil {
		basePart.DBMetadata = &metaid.MessageMetadata{}
	}
	if !mediadl.ShouldFetchXMA(ctx) {
		var mediaType string
		if (xma.PreviewImage != nil && xma.PreviewImage.PreviewImageDecorationType == "REEL") ||
			(xma.XMAPreviewImage != nil && xma.XMAPreviewImage.PreviewImageDecorationType == "REEL") {
			mediaType = "video"
		}
		basePart.Extra["fi.mau.instagram.xma_fetch_status"] = "skip"
		basePart.Extra["com.beeper.unresolved_media"] = &UnresolvedMediaContent{
			Kind:      "permanent",
			MediaType: mediaType,
			Base:      filterUnresolvedMediaContent(basePart.Content),
			FullTitle: xma.TitleText,
		}
		basePart.DBMetadata.(*metaid.MessageMetadata).XMAFetchMeta = &metaid.XMAFetchMeta{
			TargetURL: targetURL.String(),
			TargetID:  targetID,
			IsStory:   isStory,
		}
		return basePart
	}
	baseDMM := basePart.DBMetadata.(*metaid.MessageMetadata).DirectMediaMeta
	var resultPart *bridgev2.ConvertedMessagePart
	var fetchStatus string
	var fetchErr error
	if isStory {
		resultPart, fetchStatus, fetchErr = mc.fetchXMAStory(ctx, targetURL, basePart.Content, baseDMM)
	} else {
		resultPart, fetchStatus, fetchErr = mc.fetchXMAMedia(ctx, targetURL, targetID, basePart.Content, baseDMM)
	}
	if fetchErr != nil {
		zerolog.Ctx(ctx).Warn().Err(fetchErr).
			Str("target_url", xma.TargetURL).
			Int64("target_id", targetID).
			Msg("Failed to fetch XMA item")
		basePart.Extra["fi.mau.instagram.xma_fetch_status"] = fetchStatus
		return basePart
	}
	if xma.TitleText != "" {
		resultPart.Extra["com.beeper.meta.full_post_title"] = xma.TitleText
	}
	return resultPart
}

func (mc *MessageConverter) FetchUnresolvedXMA(
	ctx context.Context,
	client *instameow.Client,
	userLogin *bridgev2.UserLogin,
	portal *bridgev2.Portal,
	msg *database.Message,
	unresolvedMedia json.RawMessage,
) (*bridgev2.ConvertedEditPart, error) {
	ctx = context.WithValue(ctx, mediadl.ContextKeyIGClient, client)
	ctx = context.WithValue(ctx, mediadl.ContextKeyIntent, portal.Bridge.Bot)
	ctx = context.WithValue(ctx, mediadl.ContextKeyUserLogin, userLogin)
	ctx = context.WithValue(ctx, mediadl.ContextKeyPortal, portal)
	ctx = context.WithValue(ctx, mediadl.ContextKeyMsgID, msg.ID)
	var unresolvedMediaContent UnresolvedMediaContent
	err := json.Unmarshal(unresolvedMedia, &unresolvedMediaContent)
	if err != nil {
		return nil, fmt.Errorf("failed to unmarshal unresolved media: %w", err)
	} else if unresolvedMediaContent.Base == nil {
		return nil, fmt.Errorf("unrecognized unresolved media content")
	}
	msgMeta := msg.Metadata.(*metaid.MessageMetadata)
	if msgMeta.XMAFetched {
		zerolog.Ctx(ctx).Debug().Msg("Received fetch request for already resolved XMA item, returning no-op response")
		return nil, nil
	}
	if msgMeta.XMAFetchMeta == nil {
		return nil, mautrix.MNotFound.WithMessage("Message isn't a fetchable reel or story")
	}
	targetURL, err := url.Parse(msgMeta.XMAFetchMeta.TargetURL)
	if err != nil {
		return nil, fmt.Errorf("failed to parse target URL: %w", err)
	}
	baseContent := unresolvedMediaContent.Base
	baseDMM := msgMeta.DirectMediaMeta
	var resultPart *bridgev2.ConvertedMessagePart
	if msgMeta.XMAFetchMeta.IsStory {
		resultPart, _, err = mc.fetchXMAStory(ctx, targetURL, baseContent, baseDMM)
	} else {
		resultPart, _, err = mc.fetchXMAMedia(ctx, targetURL, msgMeta.XMAFetchMeta.TargetID, baseContent, baseDMM)
	}
	// TODO for some errors, there should be an edit part to remove the unresolved status
	if err != nil {
		return nil, err
	}
	if unresolvedMediaContent.FullTitle != "" {
		resultPart.Extra["com.beeper.meta.full_post_title"] = unresolvedMediaContent.FullTitle
	}
	if resultMeta, ok := resultPart.DBMetadata.(*metaid.MessageMetadata); ok {
		resultMeta.IGItemID = msgMeta.IGItemID
		resultMeta.IGClientContext = msgMeta.IGClientContext
		resultMeta.IGItemType = msgMeta.IGItemType
	}
	editPart := resultPart.ToEditPart(msg)
	if editPart.TopLevelExtra == nil {
		editPart.TopLevelExtra = make(map[string]any)
	}
	editPart.TopLevelExtra["com.beeper.dont_render_edited"] = true
	return editPart, nil
}

func (mc *MessageConverter) fetchXMAStory(
	ctx context.Context,
	targetURL *url.URL,
	baseContent *event.MessageEventContent,
	baseDirectMediaMeta json.RawMessage,
) (*bridgev2.ConvertedMessagePart, string, error) {
	cli := ctx.Value(mediadl.ContextKeyIGClient).(*instameow.Client)
	mediaID := path.Base(targetURL.Path)
	reelID := targetURL.Query().Get("reel_id")
	resp, err := cli.FetchReel(ctx, []string{reelID}, mediaID)
	if err != nil {
		return nil, "fetch fail", err
	}
	reel, ok := resp.Reels[reelID]
	var targetItem *responses.ReelItem
	for _, item := range reel.Items {
		if item.Pk.String() == mediaID {
			targetItem = item
			break
		}
	}
	if targetItem == nil {
		zerolog.Ctx(ctx).Warn().
			Str("reel_id", reelID).
			Str("story_media_id", mediaID).
			Str("status", resp.Status).
			Int("reels", len(resp.Reels)).
			Int("reels_media", len(resp.ReelsMedia)).
			Bool("reel_found", ok).
			Int("reel_items", len(reel.Items)).
			Msg("Story not found in reels_media response")
		fetchStatus := "item not found in response"
		if !ok {
			fetchStatus = "empty response"
		}
		return nil, fetchStatus, ErrStoryUnavailable
	}
	return mc.wrapXMAItem(ctx, &targetItem.Items, targetURL.String(), baseContent, baseDirectMediaMeta, &mediadl.MediaRefreshMeta{
		StoryMediaID: mediaID,
		StoryReelID:  reelID,
	})
}

var mediaShortcodeRegex = regexp.MustCompile(`/(?:reel|p)/([a-zA-Z0-9_-]+)/?`)

var ErrPostUnavailable = mautrix.MNotFound.WithMessage("Post isn't available")
var ErrStoryUnavailable = mautrix.MNotFound.WithMessage("Story isn't available")

func (mc *MessageConverter) fetchXMAMedia(
	ctx context.Context,
	targetURL *url.URL,
	targetID int64,
	baseContent *event.MessageEventContent,
	baseDirectMediaMeta json.RawMessage,
) (*bridgev2.ConvertedMessagePart, string, error) {
	cli := ctx.Value(mediadl.ContextKeyIGClient).(*instameow.Client)
	carouselMediaID := targetURL.Query().Get("carousel_share_child_media_id")
	var mediaShortcode string
	if match := mediaShortcodeRegex.FindStringSubmatch(targetURL.Path); len(match) > 1 {
		mediaShortcode = match[1]
	}
	resp, err := cli.FetchMedia(ctx, strconv.FormatInt(targetID, 10), mediaShortcode)
	if errors.Is(err, instameow.ErrMediaNotFound) {
		return nil, "not found", ErrPostUnavailable
	} else if err != nil {
		return nil, "fetch fail", err
	} else if len(resp.Items) == 0 {
		return nil, "empty response", fmt.Errorf("no items found in XMA media fetch response")
	}
	targetItem := resp.Items[0]
	if carouselMediaID != "" {
		for _, subitem := range targetItem.CarouselMedia {
			if strings.Contains(subitem.ID, carouselMediaID) {
				targetItem = subitem
				break
			}
		}
	}
	return mc.wrapXMAItem(ctx, targetItem, targetURL.String(), baseContent, baseDirectMediaMeta, &mediadl.MediaRefreshMeta{
		XMATargetID:     targetID,
		XMAShortcode:    mediaShortcode,
		CarouselMediaID: carouselMediaID,
	})
}

func (mc *MessageConverter) wrapXMAItem(
	ctx context.Context,
	targetItem *responses.Items,
	externalURL string,
	baseContent *event.MessageEventContent,
	baseDirectMediaMeta json.RawMessage,
	refreshMeta *mediadl.MediaRefreshMeta,
) (*bridgev2.ConvertedMessagePart, string, error) {
	var width, height int
	var bestURL string
	attachmentType := table.AttachmentTypeVideo
	for _, video := range targetItem.VideoVersions {
		if video.Width*video.Height > width*height {
			bestURL = video.URL
			width = video.Width
			height = video.Height
		}
	}
	if bestURL != "" {
		LogVideoAudioInfo(ctx, targetItem, bestURL)
	} else {
		attachmentType = table.AttachmentTypeImage
		for _, image := range targetItem.ImageVersions2.Candidates {
			if image.Width*image.Height > width*height {
				bestURL = image.URL
				width = image.Width
				height = image.Height
			}
		}
	}
	part, err := mediadl.ReuploadFileToMatrix(ctx, mediadl.ReuploadParams{
		AttachmentType: attachmentType,
		URL:            bestURL,
		Width:          width,
		Height:         height,
		RefreshMeta:    refreshMeta,
		DirectMedia:    mc.DirectMedia,
		MaxFileSize:    mc.MaxFileSize,
	})
	if err != nil {
		return nil, "reupload fail", fmt.Errorf("failed to reupload media: %w", err)
	}
	part.Content.EnsureHasHTML()
	part.Extra["external_url"] = externalURL
	part.Content.Body = baseContent.Body
	part.Content.FormattedBody = baseContent.FormattedBody
	if part.Content.FormattedBody != "" {
		part.Content.Format = event.FormatHTML
	}
	info := part.Content.Info
	// TODO support thumbnails with direct media
	if info != nil && baseContent.MsgType == event.MsgImage {
		part.DBMetadata.(*metaid.MessageMetadata).DirectMediaMeta = baseDirectMediaMeta
		info.ThumbnailURL = baseContent.URL
		info.ThumbnailFile = baseContent.File
		info.ThumbnailInfo = baseContent.Info
	}
	part.DBMetadata.(*metaid.MessageMetadata).XMAFetched = true
	return part, "", nil
}

func LogVideoAudioInfo(ctx context.Context, item *responses.Items, videoURL string) {
	var efg struct {
		VencodeTag string `json:"vencode_tag"`
	}
	if parsedURL, err := url.Parse(videoURL); err == nil {
		efgB64 := strings.TrimRight(parsedURL.Query().Get("efg"), "=")
		if efgJSON, err := base64.RawStdEncoding.DecodeString(efgB64); err == nil {
			_ = json.Unmarshal(efgJSON, &efg)
		}
	}
	var musicInfo struct {
		MusicConsumptionInfo struct {
			ShouldMuteAudio           any `json:"should_mute_audio"`
			ShouldMuteAudioReasonType any `json:"should_mute_audio_reason_type"`
		} `json:"music_consumption_info"`
	}
	_ = json.Unmarshal(item.ClipsMetadata.MusicInfo, &musicInfo)
	zerolog.Ctx(ctx).Debug().
		Str("media_id", item.Pk.String()).
		Bool("has_audio", item.HasAudio).
		Str("vencode_tag", efg.VencodeTag).
		Bool("dash_has_audio", strings.Contains(item.VideoDashManifest, `mimeType="audio/`)).
		Str("audio_type", item.ClipsMetadata.AudioType).
		Any("music_should_mute_audio", musicInfo.MusicConsumptionInfo.ShouldMuteAudio).
		Any("music_should_mute_audio_reason_type", musicInfo.MusicConsumptionInfo.ShouldMuteAudioReasonType).
		Bool("original_sound_should_mute_audio", item.ClipsMetadata.OriginalSoundInfo.ShouldMuteAudio).
		Msg("Picked XMA video version")
}
