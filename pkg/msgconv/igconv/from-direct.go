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
	"slices"
	"strconv"

	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/event"

	"go.mau.fi/mautrix-meta/pkg/instameow"
	"go.mau.fi/mautrix-meta/pkg/instameow/directtypes"
	"go.mau.fi/mautrix-meta/pkg/instameow/slidetypes"
	"go.mau.fi/mautrix-meta/pkg/messagix/table"
	"go.mau.fi/mautrix-meta/pkg/metaid"
	"go.mau.fi/mautrix-meta/pkg/msgconv/mediadl"
)

func (mc *MessageConverter) DirectToMatrix(
	ctx context.Context,
	portal *bridgev2.Portal,
	client *instameow.Client,
	userLogin *bridgev2.UserLogin,
	intent bridgev2.MatrixAPI,
	item *directtypes.Item,
	userFBIDs map[int64]int64,
) *bridgev2.ConvertedMessage {
	ctx = context.WithValue(ctx, mediadl.ContextKeyIGClient, client)
	ctx = context.WithValue(ctx, mediadl.ContextKeyIntent, intent)
	ctx = context.WithValue(ctx, mediadl.ContextKeyUserLogin, userLogin)
	ctx = context.WithValue(ctx, mediadl.ContextKeyPortal, portal)
	ctx = context.WithValue(ctx, mediadl.ContextKeyFetchXMA, false)
	ctx = context.WithValue(ctx, mediadl.ContextKeyMsgID, metaid.MakeFBMessageID(item.MessageID))
	cm := &bridgev2.ConvertedMessage{}
	if reply := item.RepliedToMessage; reply != nil && reply.MessageID != "" {
		cm.ReplyTo = &networkid.MessageOptionalPartID{MessageID: metaid.MakeFBMessageID(reply.MessageID)}
		if fbid := userFBIDs[reply.UserID]; fbid != 0 {
			cm.ReplyToUser = metaid.MakeUserID(fbid)
			cm.ReplyToLogin = metaid.MakeUserLoginID(fbid)
		}
	}
	switch item.ItemType {
	case "text":
		cm.Parts = append(cm.Parts, mc.wrapText(ctx, item.Text, directMentions(item.MentionedEntities)))
	case "like":
		cm.Parts = append(cm.Parts, mc.wrapText(ctx, cmp.Or(item.Like, "❤️"), nil))
	case "link":
		if item.Link != nil {
			cm.Parts = append(cm.Parts, mc.wrapDirectLink(ctx, item.Link))
		}
	case "media":
		cm.Parts = append(cm.Parts, mc.wrapMedia(ctx, "media", 0, directMediaReuploadParams(item.Media)))
	case "voice_media":
		if item.VoiceMedia != nil {
			cm.Parts = append(cm.Parts, mc.wrapMedia(ctx, "voice", 0, directMediaReuploadParams(item.VoiceMedia.Media)))
		}
	case "animated_media":
		cm.Parts = append(cm.Parts, mc.wrapMedia(ctx, "animated media", 0, directAnimatedReuploadParams(item.AnimatedMedia)))
	case "raven_media":
		cm.Parts = append(cm.Parts, mc.wrapDirectRaven(ctx, item.VisualMedia))
	case "action_log":
		if item.ActionLog != nil {
			part := mc.wrapAdminText(nil, item.ActionLog.Description)
			part.DontBridge = true
			cm.Parts = append(cm.Parts, part)
		}
	case "video_call_event":
		if item.VideoCallEvent != nil {
			cm.Parts = append(cm.Parts, mc.wrapAdminText(nil, item.VideoCallEvent.Description))
		}
	case "placeholder":
		if item.Placeholder != nil {
			cm.Parts = append(cm.Parts, mc.wrapAdminText(nil, cmp.Or(item.Placeholder.Message, item.Placeholder.Title)))
		}
	case "avatar_sticker":
		for i, xma := range item.AvatarSticker {
			cm.Parts = append(cm.Parts, mc.wrapMedia(ctx, "sticker", i, directXMAMediaParams(xma, table.AttachmentTypeSticker)))
		}
	case "direct_group_poll_v1":
		if len(item.DirectGroupPoll) > 0 && item.DirectGroupPoll[0] != nil && item.DirectGroupPoll[0].ActionLog != nil {
			cm.Parts = append(cm.Parts, mc.wrapAdminText(nil, item.DirectGroupPoll[0].ActionLog.Description))
		}
	case "generic_xma":
		if len(item.GenericXMA) > 0 && item.GenericXMA[0] != nil && item.GenericXMA[0].XMALayoutType == 9 {
			for i, xma := range item.GenericXMA {
				cm.Parts = append(cm.Parts, mc.wrapMedia(ctx, "multimedia", i, directXMAMediaParams(xma, table.AttachmentTypeNone)))
			}
		} else {
			cm.Parts = mc.appendDirectXMA(ctx, cm.Parts, item)
		}
	case "xma_link":
		if item.Text != "" && len(item.XMALink) > 0 && item.XMALink[0] != nil {
			cm.Parts = append(cm.Parts, mc.wrapDirectLinkXMA(ctx, item.XMALink[0], item))
		} else {
			cm.Parts = mc.appendDirectXMA(ctx, cm.Parts, item)
		}
	default:
		cm.Parts = mc.appendDirectXMA(ctx, cm.Parts, item)
	}
	cm.Parts = slices.DeleteFunc(cm.Parts, func(part *bridgev2.ConvertedMessagePart) bool { return part == nil })
	if len(cm.Parts) == 0 {
		cm.Parts = append(cm.Parts, mc.wrapUnsupportedContent(item))
	}
	return cm
}

func directMentions(entities []*directtypes.MentionedEntity) slidetypes.MentionList {
	if len(entities) == 0 {
		return nil
	}
	mentions := make(slidetypes.MentionList, 0, len(entities))
	for _, entity := range entities {
		fbid, _ := strconv.ParseInt(entity.FBID, 10, 64)
		if fbid == 0 {
			continue
		}
		mentions = append(mentions, &slidetypes.Mention{
			Offset:           entity.Offset,
			Length:           entity.Length,
			ProfileRangeType: slidetypes.ProfileRangeTypeProfile,
			UserFBID:         fbid,
		})
	}
	return mentions
}

func (mc *MessageConverter) wrapDirectLink(ctx context.Context, link *directtypes.Link) *bridgev2.ConvertedMessagePart {
	part := mc.wrapText(ctx, link.Text, nil)
	if lc := link.LinkContext; lc != nil && lc.LinkURL != "" {
		mc.addDirectLinkPreview(ctx, part, &slidetypes.XMAContent{
			TargetURL:    lc.LinkURL,
			TitleText:    lc.LinkTitle,
			SubtitleText: lc.LinkSummary,
			PreviewImage: directPreviewImage(lc.LinkImageURL, 0, 0),
		})
	}
	return part
}

func (mc *MessageConverter) wrapDirectLinkXMA(ctx context.Context, xma *directtypes.XMA, item *directtypes.Item) *bridgev2.ConvertedMessagePart {
	part := mc.wrapText(ctx, item.Text, directMentions(item.MentionedEntities))
	mc.addDirectLinkPreview(ctx, part, directXMAToSlide(xma, item))
	return part
}

func (mc *MessageConverter) addDirectLinkPreview(ctx context.Context, part *bridgev2.ConvertedMessagePart, xma *slidetypes.XMAContent) {
	preview, dbMeta, err := mc.wrapLinkPreview(ctx, xma)
	if err == nil && preview != nil {
		part.Content.BeeperLinkPreviews = []*event.BeeperLinkPreview{preview}
		part.DBMetadata = dbMeta
	}
}

func (mc *MessageConverter) appendDirectXMA(ctx context.Context, parts []*bridgev2.ConvertedMessagePart, item *directtypes.Item) []*bridgev2.ConvertedMessagePart {
	xmas := item.XMAList()
	if len(xmas) == 0 || xmas[0] == nil {
		return parts
	}
	xmaPart := mc.wrapXMA(ctx, directXMAToSlide(xmas[0], item))
	if xmaPart != nil {
		parts = append(parts, xmaPart)
	}
	if item.Text != "" {
		textPart := mc.wrapText(ctx, item.Text, directMentions(item.MentionedEntities))
		if xmaPart != nil {
			textPart.ID = XMATextBodyPartID
		}
		parts = append(parts, textPart)
	}
	return parts
}

func directXMAToSlide(xma *directtypes.XMA, item *directtypes.Item) *slidetypes.XMAContent {
	content := &slidetypes.XMAContent{
		TargetURL:          xma.TargetURL,
		TitleText:          xma.TitleText,
		SubtitleText:       xma.SubtitleText,
		HeaderTitleText:    xma.HeaderTitleText,
		HeaderSubtitleText: xma.HeaderSubtitleText,
		CaptionBodyText:    xma.CaptionBodyText,
		EyebrowText:        item.AuxiliaryText,
	}
	if item.OriginalMediaIGID != 0 {
		content.TargetID = strconv.FormatInt(item.OriginalMediaIGID, 10)
	}
	if info := xma.PreviewURLInfo; info != nil && info.URL != "" {
		content.PreviewImage = directPreviewImage(info.URL, info.Width, info.Height)
		if info.Fallback != nil {
			content.PreviewImage.FallbackURL = info.Fallback.URL
		}
	} else {
		content.PreviewImage = directPreviewImage(xma.PreviewURL, xma.PreviewWidth, xma.PreviewHeight)
	}
	return content
}

func (mc *MessageConverter) wrapDirectRaven(ctx context.Context, vm *directtypes.VisualMedia) *bridgev2.ConvertedMessagePart {
	var media *directtypes.Media
	if vm != nil {
		media = vm.Media
	}
	typeName := "image"
	if media != nil && media.MediaType == 2 {
		typeName = "video"
	}
	params := directMediaReuploadParams(media)
	if vm != nil && (vm.ViewMode == "once" || vm.ViewMode == "replayable") && (mc.DisableViewOnce || params.URL == "") {
		viewed := "viewed"
		if vm.ViewMode == "replayable" {
			viewed = "replayed"
		}
		return mc.makeViewOnceError(typeName, viewed)
	}
	return mc.wrapMedia(ctx, "raven "+typeName, 0, params)
}

func directPreviewImage(url string, width, height int) *slidetypes.XMAPreviewImage {
	if url == "" {
		return nil
	}
	return &slidetypes.XMAPreviewImage{URL: url, Width: width, Height: height}
}

func directXMAMediaParams(xma *directtypes.XMA, typ table.AttachmentType) mediadl.ReuploadParams {
	if xma == nil {
		return mediadl.ReuploadParams{}
	}
	if info := xma.PlayableURLInfo; info != nil && info.URL != "" {
		return mediadl.ReuploadParams{
			AttachmentType: table.AttachmentTypeVideo,
			URL:            info.URL,
			PreviewWidth:   info.Width,
			PreviewHeight:  info.Height,
		}
	}
	if typ == table.AttachmentTypeNone {
		typ = table.AttachmentTypeImage
		if xma.ImageVersions2 != nil {
			if best := bestVersion(xma.ImageVersions2.Candidates); best != nil {
				return mediadl.ReuploadParams{
					AttachmentType: typ,
					URL:            best.URL,
					Width:          best.Width,
					Height:         best.Height,
				}
			}
		}
	}
	info := xma.PreviewURLInfo
	if info == nil || info.URL == "" {
		return mediadl.ReuploadParams{}
	}
	return mediadl.ReuploadParams{
		AttachmentType: typ,
		URL:            info.URL,
		PreviewWidth:   info.Width,
		PreviewHeight:  info.Height,
	}
}

func directMediaReuploadParams(media *directtypes.Media) mediadl.ReuploadParams {
	if media == nil {
		return mediadl.ReuploadParams{}
	}
	if media.Audio != nil && media.Audio.AudioSrc != "" {
		return mediadl.ReuploadParams{
			AttachmentType: table.AttachmentTypeAudio,
			URL:            media.Audio.AudioSrc,
			Duration:       media.Audio.DurationMS,
		}
	}
	if best := bestVersion(media.VideoVersions); best != nil {
		return mediadl.ReuploadParams{
			AttachmentType: table.AttachmentTypeVideo,
			URL:            best.URL,
			Width:          best.Width,
			Height:         best.Height,
			Duration:       int(media.VideoDuration * 1000),
		}
	}
	if media.ImageVersions2 != nil {
		if best := bestVersion(media.ImageVersions2.Candidates); best != nil {
			return mediadl.ReuploadParams{
				AttachmentType: table.AttachmentTypeImage,
				URL:            best.URL,
				Width:          best.Width,
				Height:         best.Height,
			}
		}
	}
	return mediadl.ReuploadParams{}
}

func directAnimatedReuploadParams(am *directtypes.AnimatedMedia) mediadl.ReuploadParams {
	if am == nil || am.Images["fixed_height"] == nil {
		return mediadl.ReuploadParams{}
	}
	img := am.Images["fixed_height"]
	width, _ := strconv.Atoi(img.Width)
	height, _ := strconv.Atoi(img.Height)
	if img.WebP != "" && (am.IsSticker || img.MP4 == "") {
		return mediadl.ReuploadParams{
			AttachmentType: table.AttachmentTypeSticker,
			URL:            img.WebP,
			MimeType:       "image/webp",
			FileName:       am.AltText,
			PreviewWidth:   width,
			PreviewHeight:  height,
		}
	} else if img.MP4 != "" {
		return mediadl.ReuploadParams{
			AttachmentType: table.AttachmentTypeAnimatedImage,
			URL:            img.MP4,
			MimeType:       "video/mp4",
			PreviewWidth:   width,
			PreviewHeight:  height,
		}
	}
	return mediadl.ReuploadParams{
		AttachmentType: table.AttachmentTypeImage,
		URL:            img.URL,
		PreviewWidth:   width,
		PreviewHeight:  height,
	}
}

func bestVersion(versions []*directtypes.Version) *directtypes.Version {
	var best *directtypes.Version
	for _, v := range versions {
		if v != nil && v.URL != "" && (best == nil || v.Width*v.Height > best.Width*best.Height) {
			best = v
		}
	}
	return best
}
