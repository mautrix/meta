package connector

import (
	"context"
	"net/url"
	"regexp"
	"strings"
	"time"

	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/bridgev2/simplevent"

	"go.mau.fi/mautrix-meta/pkg/messagix/socket"
	"go.mau.fi/mautrix-meta/pkg/messagix/table"
	"go.mau.fi/mautrix-meta/pkg/metaid"
)

var marketplaceItemPathRegex = regexp.MustCompile(`^/marketplace/item/(\d+)/?$`)

func (m *MetaClient) fetchMarketplaceListing(portalKey networkid.PortalKey, threadKey int64) {
	client := m.Client
	if client == nil || !m.marketplaceFetched.Add(threadKey) {
		return
	}
	log := m.UserLogin.Log.With().Int64("thread_id", threadKey).Logger()
	ctx, cancel := context.WithTimeout(log.WithContext(m.Main.Bridge.BackgroundCtx), time.Minute)
	defer cancel()
	resp, err := client.ExecuteTasks(ctx, &socket.FetchActivityBannersTask{ThreadKey: threadKey})
	if err != nil {
		log.Warn().Err(err).Msg("Failed to fetch marketplace banner")
		return
	}
	listing := parseMarketplaceListing(resp, threadKey)
	if listing == nil {
		log.Debug().Msg("No marketplace listing found in banner response")
		return
	}
	m.UserLogin.QueueRemoteEvent(&simplevent.ChatInfoChange{
		EventMeta: simplevent.EventMeta{
			Type:      bridgev2.RemoteEventChatInfoChange,
			PortalKey: portalKey,
		},
		ChatInfoChange: &bridgev2.ChatInfoChange{ChatInfo: &bridgev2.ChatInfo{
			ExtraUpdates: func(ctx context.Context, portal *bridgev2.Portal) bool {
				portal.Metadata.(*metaid.PortalMetadata).Listing = listing
				return true
			},
		}},
	})
}

func parseMarketplaceListing(tbl *table.LSTable, threadKey int64) *metaid.MarketplaceListing {
	for _, banner := range tbl.LSInsertNewBanner {
		if banner.ThreadKey != threadKey {
			continue
		}
		itemID := findMarketplaceItemID(tbl.LSUpsertCTA, threadKey, banner.BannerClickCtaId)
		if itemID == "" {
			continue
		}
		return &metaid.MarketplaceListing{
			ID:       itemID,
			Text:     banner.Subtitle,
			ImageURL: banner.ImageUrl,
		}
	}
	return nil
}

func findMarketplaceItemID(ctas []*table.LSUpsertCTA, threadKey, bannerCtaID int64) string {
	var fallback string
	for _, cta := range ctas {
		if cta.ThreadKey != threadKey {
			continue
		}
		itemID := marketplaceItemIDFromURL(cta.ActionUrl)
		if itemID == "" {
			continue
		}
		if cta.CtaId == bannerCtaID {
			return itemID
		}
		if fallback == "" {
			fallback = itemID
		}
	}
	return fallback
}

func marketplaceItemIDFromURL(rawURL string) string {
	parsed, err := url.Parse(rawURL)
	if err != nil || (parsed.Scheme != "https" && parsed.Scheme != "http") {
		return ""
	}
	host := strings.ToLower(parsed.Hostname())
	if host != "facebook.com" && !strings.HasSuffix(host, ".facebook.com") {
		return ""
	}
	match := marketplaceItemPathRegex.FindStringSubmatch(parsed.Path)
	if match == nil {
		return ""
	}
	return match[1]
}
