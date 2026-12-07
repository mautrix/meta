package socket

import (
	"encoding/json"

	"go.mau.fi/util/jsontime"
)

type TaskPayload struct {
	EpochId     int64      `json:"epoch_id"`
	DataTraceId string     `json:"data_trace_id,omitempty"`
	Tasks       []TaskData `json:"tasks,omitempty"`
	VersionId   string     `json:"version_id"`
}

type DatabaseQuery struct {
	Database          int64       `json:"database"`
	LastAppliedCursor *string     `json:"last_applied_cursor"`
	SyncParams        *string     `json:"sync_params"`
	EpochID           int64       `json:"epoch_id"`
	DataTraceId       string      `json:"data_trace_id,omitempty"`
	Version           json.Number `json:"version"`
	FailureCount      interface{} `json:"failure_count"`
}

// IrisDatabaseQuery has the same fields as DatabaseQuery in the order the web client sends them.
type IrisDatabaseQuery struct {
	Database          int64  `json:"database"`
	EpochID           int64  `json:"epoch_id"`
	FailureCount      int64  `json:"failure_count"`
	LastAppliedCursor string `json:"last_applied_cursor"`
	SyncParams        string `json:"sync_params"`
	Version           int64  `json:"version"`
}

type IrisConnectPayload struct {
	AppID     string `json:"app_id"`
	DeviceID  string `json:"device_id"`
	Payload   string `json:"payload"`
	RequestID int    `json:"request_id"`
	Type      int    `json:"type"`
}

type IrisSyncParams struct {
	UserAgent                string             `json:"user_agent"`
	SnapshotAtMS             jsontime.UnixMilli `json:"snapshot_at_ms"`
	SnapshotAppVersion       string             `json:"snapshot_app_version,omitempty"`
	PrevalidatedGraphQLDocID string             `json:"prevalidated_graphql_doc_id"`
}

type IrisCursor struct {
	SeqID int64 `json:"seq_id"`
}

type SyncParams struct {
	Locale string `json:"locale"`
}
