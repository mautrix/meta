package messagix

import (
	"context"
	"encoding/json"
	"strings"
	"sync/atomic"

	"github.com/rs/zerolog"
)

const captureAppGraphQLVariables = `{"enable_tpq_dff_payloads":true,"enable_new_message_payloads":true,"enable_new_group_thread_payloads":true,"enable_unphased_deltas":true,"enable_folder_thread_lists":false}`

var captureSyncParamsVariant atomic.Int32

func captureSyncParamsVariantName() string {
	if captureSyncParamsVariant.Load() == 0 {
		return "app_graphql_doc_id"
	}
	return "web_prevalidated_doc_id"
}

func captureNextSyncParamsVariant() bool {
	return captureSyncParamsVariant.CompareAndSwap(0, 1)
}

func captureAppSyncParams() *string {
	params := map[string]any{
		"bloks_version":     "b8294ead91549c7c4c09ca35bbe02e6743aa5dc1c4a039cfac8c262df0f9f1d0",
		"full_height":       2560,
		"full_width":        1600,
		"gif_mime_type":     "image/gif",
		"graphql_variables": captureAppGraphQLVariables,
		"is_delta_message_delivery_processing_enabled": false,
		"is_total_message_visibility_enabled":          true,
		"is_unified_message_query":                     true,
		"locale":                                       "en_US",
		"mdcore_features": map[string]any{
			"mdcore_variant":                     "THREAD_SETTINGS_UI",
			"only_send_subscription_callback":    false,
			"resnapshot_immediately":             false,
			"should_suppress_mps_handled_deltas": true,
		},
		"mi_sot_group_feature_admin_messages_enabled": false,
		"preview_height":                 960,
		"preview_width":                  720,
		"scale":                          1.75,
		"snapshot_graphql_client_doc_id": nil,
		"snapshot_graphql_variables":     nil,
		"sticker_height":                 768,
		"sticker_width":                  480,
		"xma_blob_rollout_status":        0,
	}
	if captureSyncParamsVariant.Load() == 0 {
		params["graphql_doc_id"] = "26090498395391582247978222509"
	} else {
		params["prevalidated_graphql_doc_id"] = "29442516652055950"
	}
	data, _ := json.Marshal(params)
	str := string(data)
	return &str
}

func (c *Client) captureDB1Frame(ctx context.Context, frame []byte) error {
	var prd PublishResponseData
	if err := json.Unmarshal(frame, &prd); err == nil {
		evt := zerolog.Ctx(ctx).Debug().
			Int64("request_id", prd.RequestID).
			Int("payload_len", len(prd.Payload)).
			Strs("sp", prd.Sp).
			Int("target", prd.Target)
		if tbl, err := prd.Parse(ctx); err != nil {
			evt.AnErr("parse_error", err)
		} else {
			evt.Strs("table_fields", tbl.NonNilFields())
		}
		var unknown []string
		for _, sp := range prd.Sp {
			if strings.Contains(strings.ToLower(sp), "message") || strings.Contains(strings.ToLower(sp), "payload") {
				unknown = append(unknown, sp)
			}
		}
		evt.Strs("message_procedures", unknown).Msg("Capture: database 1 frame")
	}
	return c.handleFrame(ctx, frame)
}
