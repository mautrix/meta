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

package slidetypes

import (
	"encoding/json"

	"go.mau.fi/mautrix-meta/pkg/messagix/types"
)

type MessageContent interface {
	isMessageContent()
}

func (*MessageContentText) isMessageContent()             {}
func (*MessageContentAdminText) isMessageContent()        {}
func (*MessageContentPoll) isMessageContent()             {}
func (*MessageContentImage) isMessageContent()            {}
func (*MessageContentVideo) isMessageContent()            {}
func (*MessageContentAudio) isMessageContent()            {}
func (*MessageContentFile) isMessageContent()             {}
func (*MessageContentRavenImage) isMessageContent()       {}
func (*MessageContentRavenVideo) isMessageContent()       {}
func (*MessageContentAnimatedMedia) isMessageContent()    {}
func (*MessageContentMultiMedia) isMessageContent()       {}
func (*MessageContentSticker) isMessageContent()          {}
func (*MessageContentXMA) isMessageContent()              {}
func (*MessageContentMusicSticker) isMessageContent()     {}
func (*MessageContentAIRichResponse) isMessageContent()   {}
func (*MessageContentAISearchResponse) isMessageContent() {}
func (MessageContentUnknown) isMessageContent()           {}

type MessageContentPoll struct {
	PollID   int64
	Question string
	Options  []PollOption
}

type PollOption struct {
	ID         int64
	Text       string
	VoterFBIDs []int64
	Truncated  bool
}

type MessageContentText struct {
	TextBody string `json:"text_body"`

	Unrecognized map[string]any `json:",unknown"`
}

type MessageContentImage struct {
	Attachments []*Attachment `json:"attachments"`
	Images      []*Attachment `json:"images"`

	Unrecognized map[string]any `json:",unknown"`
}

type MessageContentVideo struct {
	Videos []*Attachment `json:"videos"`

	Unrecognized map[string]any `json:",unknown"`
}

type MessageContentMultiMedia struct {
	Attachments         []*Attachment `json:"ordered_photo_video_attachments"`
	OrderedImagesVideos []*Attachment `json:"ordered_images_videos"`

	Unrecognized map[string]any `json:",unknown"`
}

type RavenViewMode int

const (
	RavenViewModeViewOnce   RavenViewMode = 0
	RavenViewModeViewTwice  RavenViewMode = 1 // "allow replay"
	RavenViewModeKeepInChat RavenViewMode = 2
)

func (rvm RavenViewMode) ViewType() string {
	switch rvm {
	case RavenViewModeViewOnce:
		return "viewed"
	case RavenViewModeViewTwice:
		return "replayed"
	default:
		return ""
	}
}

type MessageContentRavenImage struct {
	ViewMode   RavenViewMode `json:"view_mode"`
	Attachment *Attachment   `json:"attachment"`

	Unrecognized map[string]any `json:",unknown"`
}

type MessageContentRavenVideo MessageContentRavenImage

type Attachment struct {
	Typename                        string `json:"__typename"`
	IsSlideMessagingMediaAttachment string `json:"__isSlideMessagingMediaAttachment"`

	AttachmentFBID           string `json:"attachment_fbid"`
	AttachmentType           any    `json:"attachment_type"` // Not present for raven attachments
	AttachmentCDNURL         string `json:"attachment_cdn_url"`
	AttachmentCDNFallbackURL string `json:"attachment_cdn_fallback_url"`
	PreviewCDNURL            string `json:"preview_cdn_url"`
	PreviewCDNFallbackURL    string `json:"preview_cdn_fallback_url"`
	PreviewHeight            int    `json:"preview_height"`
	PreviewWidth             int    `json:"preview_width"`

	// Only for videos
	DashManifest string `json:"dash_manifest"`

	IGFallbackURL string `json:"-"`

	AttachmentCDNURLExpiration types.StringOrInt `json:"attachment_cdn_url_expiration_timestamp_seconds"`
	PreviewCDNURLExpiration    types.StringOrInt `json:"preview_cdn_url_expiration_timestamp_seconds"`
	Filename                   string            `json:"filename"`
	Filesize                   types.StringOrInt `json:"filesize"`
	MimeType                   string            `json:"mime_type"`
	PlayableDurationMS         types.StringOrInt `json:"playable_duration_ms"`

	Unrecognized map[string]any `json:",unknown"`
}

type MessageContentFile struct {
	Attachment *Attachment
	FileName   string
	Files      []*Attachment `json:"files"`
}

type MessageContentAudio struct {
	AudioAttachments []*AudioAttachment `json:"audio_attachments"`
	Audios           []*Attachment      `json:"audios"`

	Unrecognized map[string]any `json:",unknown"`
}

type AudioAttachment struct {
	AttachmentFBID     string `json:"attachment_fbid"`
	WaveformData       []any  `json:"waveform_data"`
	PlayableDurationMS int    `json:"playable_duration_ms"`
	AttachmentCDNURL   string `json:"attachment_cdn_url"`

	IGFallbackURL string `json:"-"`

	Unrecognized map[string]any `json:",unknown"`
}

type MessageContentAnimatedMedia struct {
	AnimatedMedia []*AnimatedAttachment `json:"animated_media"`

	Unrecognized map[string]any `json:",unknown"`
}

type AnimatedAttachment struct {
	AttachmentFBID    string `json:"attachment_fbid"`
	TitleText         string `json:"title_text"`
	PreviewCDNURL     string `json:"preview_cdn_url"`
	AltText           string `json:"alt_text"`
	AttachmentWebpURL string `json:"attachment_webp_url"`
	PreviewHeight     int    `json:"preview_height"`
	PreviewWidth      int    `json:"preview_width"`
	IsSticker         bool   `json:"is_sticker"`
	AttachmentMP4URL  string `json:"attachment_mp4_url"`

	Unrecognized map[string]any `json:",unknown"`
}

type MessageContentAdminText struct {
	IsReactionActionLog         bool           `json:"is_reaction_action_log"`
	AdminTextType               string         `json:"admin_text_type"`
	TextFragments               []TextFragment `json:"text_fragments"`
	XMAT                        *struct {
		Text string `json:"text"`
	} `json:"xmat"`
	PollV1                      *OpenPollData  `json:"poll_v1"`
	PollV2                      *OpenPollData  `json:"poll_v2"`
	PollNewOptionIDs            []string       `json:"poll_new_option_ids"`
	PollAddedVoteOptionIDs      []string       `json:"poll_added_vote_option_ids"`
	PollRemovedVoteOptionIDs    []string       `json:"poll_removed_vote_option_ids"`
	PollAdminMessageSummaryText string         `json:"poll_admin_message_summary_text"`
	CompanionXMA                *XMAContent    `json:"companion_xma"`

	Unrecognized map[string]any `json:",unknown"`
}

type OpenPollData struct {
	ParticipantCount int               `json:"participant_count"`
	Question         *OpenPollQuestion `json:"question"`
	Options          []*OpenPollOption `json:"options"`
}

type OpenPollQuestion struct {
	PollID              types.StringOrInt `json:"poll_id"`
	PollType            string            `json:"poll_type"`
	PollQuestionText    string            `json:"poll_question_text"`
	ViewerCanDeletePoll bool              `json:"viewer_can_delete_poll"`
	ViewerHasVoted      bool              `json:"viewer_has_voted"`
}

type OpenPollOption struct {
	OptionID                   types.StringOrInt `json:"option_id"`
	OptionText                 string            `json:"option_text"`
	OptionUserID               types.StringOrInt `json:"option_user_id"`
	TotalVoteCount             int64             `json:"total_vote_count"`
	SortKeyCreationTimestampMS types.StringOrInt `json:"sort_key_creation_timestamp_ms"`
}

type TextFragment struct {
	Plaintext    string        `json:"plaintext"`
	LinkFragment *LinkFragment `json:"link_fragment"`

	Unrecognized map[string]any `json:",unknown"`
}

type LinkFragment struct {
	URI string `json:"uri"`

	Unrecognized map[string]any `json:",unknown"`
}

type MessageContentSticker struct {
	StickerFBID   string `json:"sticker_fbid"`
	AnimatedURL   string `json:"animated_url"`
	AltText       string `json:"alt_text"`
	PreviewURL    string `json:"preview_url"`
	PreviewHeight int    `json:"preview_height"`
	PreviewWidth  int    `json:"preview_width"`

	Unrecognized map[string]any `json:",unknown"`
}

type MessageContentXMA struct {
	XMA         *XMAContent `json:"xma"`
	XMATextBody string      `json:"xma_text_body"`

	Unrecognized map[string]any `json:",unknown"`
}

type XMAContent struct {
	Typename               string           `json:"__typename"`
	XMAHeaderTitle         any              `json:"xmaHeaderTitle"`
	XMATitle               string           `json:"xmaTitle"`
	XMAPreviewImage        *XMAPreviewImage `json:"xmaPreviewImage"`
	TitleText              string           `json:"title_text"`
	HeaderTitleText        string           `json:"header_title_text"`
	PreviewImage           *XMAPreviewImage `json:"preview_image"`
	TargetID               string           `json:"target_id"`
	TargetURL              string           `json:"target_url"`
	HeaderIcon             *XMAIcon         `json:"header_icon"`
	HeaderSubtitleText     string           `json:"header_subtitle_text"`
	VerifiedType           string           `json:"verified_type"`
	CaptionBodyText        string           `json:"caption_body_text"`
	SubtitleText           string           `json:"subtitle_text"`
	SubtitleDecorationType any              `json:"subtitle_decoration_type"`
	CTAButtons             []*CTAButton     `json:"cta_buttons"`
	DefaultCTA             *CTAButton       `json:"default_cta"`
	DescriptionText        string           `json:"description_text"`
	SourceText             string           `json:"source_text"`
	PreviewLayoutType      string           `json:"preview_layout_type"`
	PreviewExtraURLsInfo   []any            `json:"preview_extra_urls_info"`
	OverlayTitle           any              `json:"overlay_title"`
	OverlayDescription     any              `json:"overlay_description"`
	OverlayIconGlyph       any              `json:"overlay_icon_glyph"`
	Favicon                any              `json:"favicon"`
	EyebrowText            string           `json:"eyebrow_text"`
	CollapsibleID          any              `json:"collapsible_id"`
	BodyText               string           `json:"body_text"`
	XMAContentType         string           `json:"xma_content_type"`
	XMADataclass           string           `json:"xma_dataclass"`
	UnifiedResponsePayload string           `json:"unified_response_payload"`
	IsShareable            *bool            `json:"is_shareable"`

	Unrecognized map[string]any `json:",unknown"`
}

type CTAButton struct {
	ActionURL string            `json:"action_url"`
	CTAType   string            `json:"cta_type"`
	Title     string            `json:"title"`
	NativeURL string            `json:"native_url"`
	TargetID  types.StringOrInt `json:"target_id"`

	Unrecognized map[string]any `json:",unknown"`
}

type XMAIcon struct {
	URL string `json:"url"`

	Unrecognized map[string]any `json:",unknown"`
}

type XMAPreviewImage struct {
	URL                        string `json:"url"`
	FallbackURL                string `json:"fallback_url"`
	Width                      int    `json:"width"`
	Height                     int    `json:"height"`
	PreviewImageDecorationType string `json:"preview_image_decoration_type"`
	MimeType                   string `json:"mime_type"`

	Unrecognized map[string]any `json:",unknown"`
}

type MessageContentMusicSticker struct {
	MediaContentFBID string `json:"media_content_fbid"`
	AudioTrack       struct {
		Web30SPreviewDownloadURL string `json:"web_30s_preview_download_url"`
		Title                    string `json:"title"`
		DisplayArtist            string `json:"display_artist"`
	} `json:"audio_track"`
	AudioAssetID    string `json:"audio_asset_id"`
	AttributionLink string `json:"attribution_link"`
	PreviewURL      string `json:"preview_url"`

	Unrecognized map[string]any `json:",unknown"`
}

type MessageContentAIRichResponse struct { // TODO confirm types, these haven't been observed in the wild yet
	UnifiedResponse        string `json:"unified_response"`
	UnifiedResponsePayload any    `json:"unified_response_payload"`

	Unrecognized map[string]any `json:",unknown"`
}

type MessageContentAISearchResponse struct { // TODO confirm types, these haven't been observed in the wild yet
	MessageTextBody string           `json:"messasge_text_body"`
	SearchSources   []AISearchSource `json:"search_sources"`

	Unrecognized map[string]any `json:",unknown"`
}

type AISearchSource struct {
	Typename string `json:"__typename"`

	SourceTitle    string `json:"source_title"`
	SourceSubtitle string `json:"source_subtitle"`
	SourceURL      string `json:"source_url"`

	Unrecognized map[string]any `json:",unknown"`
}

type MessageContentUnknown map[string]any

type MessageContentWrapper struct {
	TypeName              string         `json:"__typename"`
	IsSlideMessageContent string         `json:"__isSlideMessageContent"`
	TextBody              string         `json:"text_body"`
	Content               MessageContent `json:"-"`
}

type marshalableContent MessageContentWrapper

func (mc *MessageContentWrapper) UnmarshalJSON(data []byte) (err error) {
	err = json.Unmarshal(data, (*marshalableContent)(mc))
	if err != nil {
		return err
	}
	switch mc.TypeName {
	case "SlideMessageText", "FBMessageTextContent":
		mc.Content = &MessageContentText{}
	case "SlideMessageAdminText", "FBMessageXMATContent":
		mc.Content = &MessageContentAdminText{}
	case "SlideMessageImageContent", "FBMessageImagesContent":
		mc.Content = &MessageContentImage{}
	case "SlideMessageVideosContent", "FBMessageVideosContent":
		mc.Content = &MessageContentVideo{}
	case "SlideMessageAudiosContent", "FBMessageAudiosContent":
		mc.Content = &MessageContentAudio{}
	case "FBMessageFilesContent":
		mc.Content = &MessageContentFile{}
	case "SlideMessageAnimatedMediaContent", "FBMessageGifsContent":
		mc.Content = &MessageContentAnimatedMedia{}
	case "SlideMessageRavenImageContent":
		mc.Content = &MessageContentRavenImage{}
	case "SlideMessageRavenVideoContent":
		mc.Content = &MessageContentRavenVideo{}
	case "SlideMessageMultiMediaContent", "FBMessageMultiMediaContent":
		mc.Content = &MessageContentMultiMedia{}
	case "FBMessageStickerContent",
		"SlideMessageStoreStickerContent",
		"SlideMessageAvatarStickerXMAContent",
		"SlideMessageCutoutStickerXMAContent",
		"SlideMessageAIStickerXMAContent":
		mc.Content = &MessageContentSticker{}
	case "SlideMessageXMAContent", "FBMessageXMAContent":
		mc.Content = &MessageContentXMA{}
	case "SlideMessageMusicStickerXMAContent":
		mc.Content = &MessageContentMusicSticker{}
	case "SlideMessageGenAIRichResponseXMAContent":
		mc.Content = &MessageContentAIRichResponse{}
	case "SlideMessageGenAISearchPluginResponseXMAContent":
		mc.Content = &MessageContentAISearchResponse{}
	default:
		var unknown map[string]any
		err = json.Unmarshal(data, &unknown)
		mc.Content = MessageContentUnknown(unknown)
		return err
	}
	err = json.Unmarshal(data, mc.Content)
	return err
}

func (mc *MessageContentWrapper) MarshalJSON() ([]byte, error) {
	return json.Marshal(&mc.Content)
}
