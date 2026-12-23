package table

import (
	"strconv"
)

type LSUpdateSearchQueryStatus struct {
	Query           string `index:"0" json:",omitempty"`
	Unknown         int64  `index:"1" json:",omitempty"`
	StatusSecondary int64  `index:"2" json:",omitempty"`
	EndTimeMs       int64  `index:"3" json:",omitempty"`
	ResultCount     int64  `index:"4" json:",omitempty"`

	Unrecognized map[int]any `json:",omitempty"`
}

type LSInsertSearchResult struct {
	Query                       string     `index:"0" dsindex:"0" json:",omitempty"`
	ResultId                    string     `index:"1" dsindex:"1" json:",omitempty"`
	GlobalIndex                 int64      `index:"2" dsindex:"2" json:",omitempty"`
	Type_                       SearchType `index:"3" dsindex:"3" json:",omitempty"`
	ThreadType                  ThreadType `index:"4" dsindex:"4" json:",omitempty"`
	DisplayName                 string     `index:"5" dsindex:"5" json:",omitempty"`
	ProfilePicUrl               string     `index:"6" dsindex:"6" json:",omitempty"`
	SecondaryProfilePicUrl      string     `index:"7" dsindex:"7" json:",omitempty"`
	ContextLine                 string     `index:"8" dsindex:"8" json:",omitempty"`
	MessageId                   string     `index:"9" dsindex:"9" json:",omitempty"`
	MessageTimestampMs          int64      `index:"10" dsindex:"10" json:",omitempty"`
	BlockedByViewerStatus       int64      `index:"11" dsindex:"11" json:",omitempty"`
	IsVerified                  bool       `index:"12" dsindex:"12" json:",omitempty"`
	IsInteropEligible           bool       `index:"13" dsindex:"13" json:",omitempty"`
	RestrictionType             int64      `index:"14" dsindex:"14" json:",omitempty"`
	IsGroupsXacEligible         bool       `index:"15" dsindex:"16" json:",omitempty"`
	IsInvitedToCmChannel        bool       `index:"16" dsindex:"17" json:",omitempty"`
	IsEligibleForCmInvite       bool       `index:"17" dsindex:"18" json:",omitempty"`
	CanViewerMessage            bool       `index:"18" dsindex:"21" json:",omitempty"`
	IsWaAddressable             bool       `index:"19" json:",omitempty"`
	WaEligibility               int64      `index:"20" json:",omitempty"`
	IsArmadilloTlcEligible      bool       `index:"21" dsindex:"24" json:",omitempty"`
	CommunityId                 int64      `index:"22" json:",omitempty"`
	OtherUserId                 int64      `index:"23" dsindex:"26" json:",omitempty"`
	ThreadJoinLinkHash          int64      `index:"24" json:",omitempty"`
	SupportsE2eeSpamdStorage    bool       `index:"25" json:",omitempty"`
	DefaultE2eeThreads          bool       `index:"26" dsindex:"31" json:",omitempty"`
	IsRestrictedByViewer        bool       `index:"27" json:",omitempty"`
	DefaultE2eeThreadOneToOne   bool       `index:"28" dsindex:"33" json:",omitempty"`
	HasCutoverThread            bool       `index:"29" dsindex:"34" json:",omitempty"`
	IsViewerUnconnected         bool       `index:"30" dsindex:"36" json:",omitempty"`
	ResultIgid                  string     `index:"31" json:",omitempty"`
	SecondaryContextLine        string     `index:"32" dsindex:"43" json:",omitempty"`
	IsInstamadilloCutover       bool       `index:"33" dsindex:"44" json:",omitempty"`
	IsDisappearingModeSettingOn bool       `index:"34" dsindex:"45" json:",omitempty"`

	Unrecognized map[int]any `json:",omitempty"`
}

func (lsisr *LSInsertSearchResult) GetUsername() string {
	return ""
}

func (lsisr *LSInsertSearchResult) GetName() string {
	return lsisr.DisplayName
}

func (lsisr *LSInsertSearchResult) GetAvatarURL() string {
	return lsisr.ProfilePicUrl
}

func (lsisr *LSInsertSearchResult) GetFBID() int64 {
	if lsisr.OtherUserId != 0 {
		return lsisr.OtherUserId
	}
	if lsisr.ThreadType.IsOneToOne() {
		fbid, _ := strconv.ParseInt(lsisr.ResultId, 10, 64)
		return fbid
	}
	return 0
}

type LSInsertSearchSection struct {
	Query         string `index:"0" json:",omitempty"`
	GlobalIndex   int64  `index:"1" json:",omitempty"`
	DisplayName   string `index:"2" json:",omitempty"`
	AnalyticsName string `index:"3" json:",omitempty"`
	StartIndex    int64  `index:"4" json:",omitempty"`
	EndIndex      int64  `index:"5" json:",omitempty"`

	Unrecognized map[int]any `json:",omitempty"`
}
