package messagix

import (
	"context"
	"fmt"
	"strconv"
	"strings"
)

const (
	maxStickerTrayPages = 5
	maxStickerPackPages = 10
	// Without a larger box the picker query returns thumbnails instead of full-size stickers.
	stickerMediaSize = 512
)

type StickerPack struct {
	ID   string
	Name string
}

type Sticker struct {
	ID     string
	Label  string
	URL    string
	Width  int
	Height int
}

type stickerPageInfo struct {
	EndCursor   string `json:"end_cursor"`
	HasNextPage bool   `json:"has_next_page"`
}

type stickerTrayPacks struct {
	Edges []struct {
		Node *struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"node"`
	} `json:"edges"`
	PageInfo stickerPageInfo `json:"page_info"`
}

type stickerStore struct {
	ID        string            `json:"id"`
	TrayPacks *stickerTrayPacks `json:"tray_packs"`
}

type stickerImage struct {
	URI    string `json:"uri"`
	Width  int    `json:"width"`
	Height int    `json:"height"`
}

type stickersInPack struct {
	ID       string `json:"id"`
	Stickers *struct {
		Edges []struct {
			Node *struct {
				ID                 string        `json:"id"`
				Label              string        `json:"label"`
				AccessibilityLabel string        `json:"accessibility_label"`
				Image              *stickerImage `json:"image"`
				AnimatedImage      *stickerImage `json:"animated_image"`
			} `json:"node"`
		} `json:"edges"`
		PageInfo stickerPageInfo `json:"page_info"`
	} `json:"stickers"`
}

func isStickerFBID(id string) bool {
	parsed, err := strconv.ParseInt(id, 10, 64)
	return err == nil && parsed > 0 && strconv.FormatInt(parsed, 10) == id
}

func (info stickerPageInfo) hasNext(page, maxPages int) bool {
	return info.HasNextPage && info.EndCursor != "" && page < maxPages
}

func (c *Client) fetchNativeStickerTray(ctx context.Context) ([]StickerPack, error) {
	var packs []StickerPack
	seenPacks := make(map[string]struct{})
	var cursor string
	for page := 1; ; page++ {
		vars := map[string]any{
			"media_type":     "image/webp",
			"scaling_factor": "3.0",
		}
		if cursor != "" {
			vars["after"] = cursor
		}
		var resp struct {
			Viewer *struct {
				StickerStore *struct {
					TrayPacks *struct {
						Nodes []struct {
							ID   string `json:"id"`
							Name string `json:"name"`
						} `json:"nodes"`
						PageInfo stickerPageInfo `json:"page_info"`
					} `json:"tray_packs"`
				} `json:"sticker_store"`
			} `json:"viewer"`
		}
		if err := c.makeGraphQLRequest(ctx, "FetchDownloadedStickerPacksQuery", vars, &resp); err != nil {
			return nil, err
		} else if resp.Viewer == nil || resp.Viewer.StickerStore == nil || resp.Viewer.StickerStore.TrayPacks == nil {
			return nil, fmt.Errorf("response didn't contain sticker tray")
		}
		tray := resp.Viewer.StickerStore.TrayPacks
		for _, node := range tray.Nodes {
			if !isStickerFBID(node.ID) {
				continue
			} else if _, ok := seenPacks[node.ID]; ok {
				continue
			}
			name := strings.TrimSpace(node.Name)
			if name == "" {
				name = "Facebook stickers"
			}
			seenPacks[node.ID] = struct{}{}
			packs = append(packs, StickerPack{ID: node.ID, Name: name})
		}
		if !tray.PageInfo.hasNext(page, maxStickerTrayPages) {
			return packs, nil
		}
		cursor = tray.PageInfo.EndCursor
	}
}

func (c *Client) fetchNativeStickerPack(ctx context.Context, packID string) ([]Sticker, error) {
	var packResp struct {
		Nodes []struct {
			ID       string `json:"id"`
			Stickers *struct {
				Nodes []struct {
					ID string `json:"id"`
				} `json:"nodes"`
			} `json:"stickers"`
		} `json:"nodes"`
	}
	err := c.makeGraphQLRequest(ctx, "FetchStickerPacksQuery", map[string]any{
		"pack_ids":       []string{packID},
		"media_type":     "image/webp",
		"scaling_factor": 3.0,
	}, &packResp)
	if err != nil {
		return nil, err
	}
	var stickerIDs []string
	seenIDs := make(map[string]struct{})
	foundPack := false
	for _, node := range packResp.Nodes {
		if node.ID != packID || node.Stickers == nil {
			continue
		}
		foundPack = true
		for _, s := range node.Stickers.Nodes {
			if !isStickerFBID(s.ID) {
				continue
			} else if _, ok := seenIDs[s.ID]; ok {
				continue
			}
			seenIDs[s.ID] = struct{}{}
			stickerIDs = append(stickerIDs, s.ID)
		}
		break
	}
	if !foundPack {
		return nil, fmt.Errorf("response didn't contain requested sticker pack")
	}
	const batchSize = 40
	var stickers []Sticker
	for start := 0; start < len(stickerIDs); start += batchSize {
		end := min(start+batchSize, len(stickerIDs))
		var resp struct {
			Nodes []struct {
				ID                 string        `json:"id"`
				Label              string        `json:"label"`
				AccessibilityLabel string        `json:"accessibility_label"`
				AnimatedImage      *stickerImage `json:"animated_image"`
				ThreadImage        *stickerImage `json:"thread_image"`
				PreviewImage       *stickerImage `json:"preview_image"`
			} `json:"nodes"`
		}
		err = c.makeGraphQLRequest(ctx, "FetchStickersWithPreviewsQuery", map[string]any{
			"sticker_ids":            stickerIDs[start:end],
			"preview_size":           stickerMediaSize,
			"animated_media_type":    "image/webp",
			"media_type":             "image/webp",
			"scaling_factor":         "3.0",
			"sticker_labels_enabled": true,
			"sticker_state_enabled":  true,
		}, &resp)
		if err != nil {
			return nil, err
		}
		for _, node := range resp.Nodes {
			if !isStickerFBID(node.ID) {
				continue
			}
			var img *stickerImage
			switch {
			case node.AnimatedImage != nil && node.AnimatedImage.URI != "":
				img = node.AnimatedImage
			case node.ThreadImage != nil && node.ThreadImage.URI != "":
				img = node.ThreadImage
			case node.PreviewImage != nil && node.PreviewImage.URI != "":
				img = node.PreviewImage
			default:
				continue
			}
			label := node.Label
			if label == "" {
				label = node.AccessibilityLabel
			}
			stickers = append(stickers, Sticker{
				ID:     node.ID,
				Label:  label,
				URL:    img.URI,
				Width:  img.Width,
				Height: img.Height,
			})
		}
	}
	return stickers, nil
}

func (c *Client) FetchStickerTray(ctx context.Context) ([]StickerPack, error) {
	if c == nil {
		return nil, ErrClientIsNil
	} else if c.UseNativeTransport() {
		return c.fetchNativeStickerTray(ctx)
	}
	var card struct {
		PickerPlugins *struct {
			StickerPicker *struct {
				StickerStore *stickerStore `json:"sticker_store"`
			} `json:"sticker_picker"`
		} `json:"picker_plugins"`
	}
	err := c.makeGraphQLRequest(ctx, "CometStickerPickerCardQuery", map[string]any{
		"feedbackID": nil, "scale": 1, "stickerInterface": "MESSAGES",
	}, &card)
	if err != nil {
		return nil, err
	} else if card.PickerPlugins == nil || card.PickerPlugins.StickerPicker == nil ||
		card.PickerPlugins.StickerPicker.StickerStore == nil {
		return nil, fmt.Errorf("response didn't contain sticker store")
	}
	store := card.PickerPlugins.StickerPicker.StickerStore
	storeID := store.ID
	var packs []StickerPack
	seenPacks := make(map[string]struct{})
	for page := 1; ; page++ {
		if store.TrayPacks == nil {
			return nil, fmt.Errorf("response didn't contain sticker tray")
		}
		for _, edge := range store.TrayPacks.Edges {
			if edge.Node == nil || !isStickerFBID(edge.Node.ID) {
				continue
			} else if _, ok := seenPacks[edge.Node.ID]; ok {
				continue
			}
			name := strings.TrimSpace(edge.Node.Name)
			if name == "" {
				name = "Facebook stickers"
			}
			seenPacks[edge.Node.ID] = struct{}{}
			packs = append(packs, StickerPack{ID: edge.Node.ID, Name: name})
		}
		info := store.TrayPacks.PageInfo
		if !info.hasNext(page, maxStickerTrayPages) {
			return packs, nil
		} else if storeID == "" {
			return nil, fmt.Errorf("response didn't contain sticker store ID")
		}
		var next struct {
			Store *stickerStore `json:"fetch__StickerStore"`
		}
		err = c.makeGraphQLRequest(ctx, "useCometStickerPickerTrayPacksPaginationQuery", map[string]any{
			"after_cursor": info.EndCursor, "count": 20, "id": storeID, "scale": 1,
			"stickerInterface": "MESSAGES", "thumbnailHeight": 20, "thumbnailWidth": 20,
		}, &next)
		if err != nil {
			return nil, err
		} else if next.Store == nil {
			return nil, fmt.Errorf("response didn't contain sticker store")
		}
		store = next.Store
	}
}

func (c *Client) FetchStickerPack(ctx context.Context, packID string) ([]Sticker, error) {
	if c == nil {
		return nil, ErrClientIsNil
	} else if !isStickerFBID(packID) {
		return nil, fmt.Errorf("invalid sticker pack ID")
	} else if c.UseNativeTransport() {
		return c.fetchNativeStickerPack(ctx, packID)
	}
	var root struct {
		Pack *stickersInPack `json:"sticker_pack"`
	}
	err := c.makeGraphQLRequest(ctx, "CometStickerPickerPackContentRootQuery", map[string]any{
		"packID": packID, "scale": 1, "stickerHeight": stickerMediaSize, "stickerWidth": stickerMediaSize,
	}, &root)
	if err != nil {
		return nil, err
	}
	pack := root.Pack
	var stickers []Sticker
	for page := 1; ; page++ {
		if pack == nil || pack.ID != packID || pack.Stickers == nil {
			return nil, fmt.Errorf("response didn't contain requested sticker pack")
		}
		for _, edge := range pack.Stickers.Edges {
			node := edge.Node
			if node == nil || !isStickerFBID(node.ID) {
				continue
			}
			mediaURL := ""
			if node.AnimatedImage != nil && node.AnimatedImage.URI != "" {
				mediaURL = node.AnimatedImage.URI
			} else if node.Image != nil && node.Image.URI != "" {
				mediaURL = node.Image.URI
			} else {
				continue
			}
			label := node.Label
			if label == "" {
				label = node.AccessibilityLabel
			}
			sticker := Sticker{ID: node.ID, Label: label, URL: mediaURL}
			if node.Image != nil {
				sticker.Width, sticker.Height = node.Image.Width, node.Image.Height
			}
			stickers = append(stickers, sticker)
		}
		info := pack.Stickers.PageInfo
		if !info.hasNext(page, maxStickerPackPages) {
			return stickers, nil
		}
		var next struct {
			Pack *stickersInPack `json:"node"`
		}
		err = c.makeGraphQLRequest(ctx, "CometStickerPickerPackContentPaginationQuery", map[string]any{
			"after": info.EndCursor, "first": 40, "id": packID, "scale": 1, "sticker_height": stickerMediaSize, "sticker_width": stickerMediaSize,
		}, &next)
		if err != nil {
			return nil, err
		}
		pack = next.Pack
	}
}
