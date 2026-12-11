package connector

import (
	"context"
	"encoding/json"
	"os"
	"testing"

	"go.mau.fi/mautrix-meta/pkg/messagix"
	"go.mau.fi/mautrix-meta/pkg/messagix/table"
	"go.mau.fi/mautrix-meta/pkg/metaid"
)

func TestParseMarketplaceListing(t *testing.T) {
	data, err := os.ReadFile("testdata/marketplace_banner.json")
	if err != nil {
		t.Fatal(err)
	}
	var resp messagix.PublishResponseData
	if err = json.Unmarshal(data, &resp); err != nil {
		t.Fatal(err)
	}
	tbl, err := resp.Parse(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	const threadKey = 2000000000000002
	listing := parseMarketplaceListing(tbl, threadKey)
	if listing == nil {
		t.Fatal("no listing parsed")
	}
	want := metaid.MarketplaceListing{
		ID:       "1000000000000002",
		Text:     "CA$25,000 - 1 Bed 1 Bath House",
		ImageURL: "https://scontent.example.fbcdn.net/banner.jpg",
	}
	if *listing != want {
		t.Errorf("got %+v, want %+v", *listing, want)
	}
	if parseMarketplaceListing(tbl, threadKey+1) != nil {
		t.Error("listing returned for another thread")
	}
}

func TestFindMarketplaceItemID(t *testing.T) {
	const threadKey = 1
	ctas := []*table.LSUpsertCTA{
		{CtaId: 10, ThreadKey: threadKey, ActionUrl: "https://www.facebook.com/marketplace/profile/5/"},
		{CtaId: 11, ThreadKey: 2, ActionUrl: "https://www.facebook.com/marketplace/item/200/"},
		{CtaId: 12, ThreadKey: threadKey, ActionUrl: "https://evil.example/marketplace/item/300/"},
		{CtaId: 13, ThreadKey: threadKey, ActionUrl: "https://www.facebook.com/marketplace/item/400/"},
		{CtaId: 14, ThreadKey: threadKey, ActionUrl: "https://facebook.com/marketplace/item/500/?ref=banner"},
	}
	if got := findMarketplaceItemID(ctas, threadKey, 14); got != "500" {
		t.Errorf("banner click CTA: got %q, want 500", got)
	}
	if got := findMarketplaceItemID(ctas, threadKey, 99); got != "400" {
		t.Errorf("fallback: got %q, want 400", got)
	}
	if got := findMarketplaceItemID(ctas[:3], threadKey, 12); got != "" {
		t.Errorf("no facebook item URL: got %q, want empty", got)
	}
}

func TestMarketplaceItemIDFromURL(t *testing.T) {
	tests := map[string]string{
		"https://www.facebook.com/marketplace/item/100/":        "100",
		"https://WWW.Facebook.com:443/marketplace/item/200/":    "200",
		"http://m.facebook.com/marketplace/item/300":            "300",
		"javascript://www.facebook.com/marketplace/item/400/":   "",
		"https://facebook.com.evil.example/marketplace/item/5/": "",
		"https://www.facebook.com/marketplace/profile/6/":       "",
	}
	for rawURL, want := range tests {
		if got := marketplaceItemIDFromURL(rawURL); got != want {
			t.Errorf("%s: got %q, want %q", rawURL, got, want)
		}
	}
}
