package table

import "strings"

func (xma *WrappedXMA) IsURLPreview() bool {
	return xma.CTA != nil &&
		xma.CTA.Type_ == "xma_web_url" &&
		xma.CTA.TargetId == 0 &&
		xma.CTA.NativeUrl == "" &&
		strings.Contains(xma.CTA.ActionUrl, "/l.php?")
}

func (xma *WrappedXMA) IsCallLog() bool {
	return xma.CTA != nil && strings.HasPrefix(xma.CTA.Type_, "xma_rtc_")
}

func (xma *WrappedXMA) IsPoll() bool {
	return xma.CTA != nil && strings.HasPrefix(xma.CTA.Type_, "xma_poll_")
}

func (xma *WrappedXMA) IsLiveLocation() bool {
	return xma.CTA != nil && xma.CTA.Type_ == "xma_live_location_sharing"
}
