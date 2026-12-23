package securehistory

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"go.mau.fi/mautrix-meta/pkg/messagix/datascript"
)

const (
	nativeTaskAttachmentRestore = "50020"
	nativeTaskMessageRangeQuery = "50030"
)

func dsMap(v any) map[any]any {
	m, _ := v.(map[any]any)
	return m
}

func dsList(v any) []any {
	if l, ok := v.(*[]any); ok && l != nil {
		return *l
	}
	l, _ := v.([]any)
	return l
}

func dsString(v any) string {
	switch t := v.(type) {
	case string:
		return t
	case []byte:
		return string(t)
	default:
		return ""
	}
}

func dsIDString(v any) string {
	switch t := v.(type) {
	case string:
		return t
	case int64:
		return strconv.FormatInt(t, 10)
	case []byte:
		return string(t)
	default:
		return ""
	}
}

func dsInt64(v any) int64 {
	switch t := v.(type) {
	case int64:
		return t
	case string:
		n, _ := strconv.ParseInt(t, 10, 64)
		return n
	default:
		return 0
	}
}

func dsBoolPtr(m map[any]any, key string) *bool {
	raw, ok := m[key]
	if !ok || raw == nil {
		return nil
	}
	var b bool
	switch t := raw.(type) {
	case bool:
		b = t
	case int64:
		b = t != 0
	default:
		return nil
	}
	return &b
}

func dsBytes(v any) ([]byte, error) {
	switch t := v.(type) {
	case nil:
		return nil, nil
	case []byte:
		return bytes.Clone(t), nil
	case string:
		if t == "" {
			return nil, nil
		}
		return base64.StdEncoding.DecodeString(t)
	default:
		return nil, fmt.Errorf("unexpected archive binary field type %T", v)
	}
}

func dsRawJSON(v any) json.RawMessage {
	switch t := v.(type) {
	case nil:
		return nil
	case string:
		if t == "" {
			return nil
		}
		if json.Valid([]byte(t)) {
			return json.RawMessage(t)
		}
		data, err := json.Marshal(t)
		if err != nil {
			return nil
		}
		return data
	case []byte:
		if len(t) == 0 {
			return nil
		}
		if json.Valid(t) {
			return bytes.Clone(t)
		}
		data, err := json.Marshal(string(t))
		if err != nil {
			return nil
		}
		return data
	default:
		data, err := json.Marshal(t)
		if err != nil {
			return nil
		}
		return data
	}
}

func dsEncryptionVersion(v any) string {
	switch t := v.(type) {
	case string:
		return t
	case int64:
		switch t {
		case 0:
			return ""
		case 2:
			return "ENCRYPTION_KDF_WITH_VERSION"
		case 3:
			return "ENCRYPTION_KDF_WITH_NULL_SALT"
		case 4:
			return "ENCRYPTION_KDF_WITH_NULL_SALT_DF_CANARY"
		default:
			return strconv.FormatInt(t, 10)
		}
	default:
		return ""
	}
}

func decodeNativeArchiveProtobuf(m map[any]any, suppKey string) (*ArchiveProtobuf, error) {
	if len(m) == 0 {
		return nil, nil
	}
	encRaw := m["encrypted_protobuf"]
	if encRaw == nil {
		encRaw = m["encrypted_protobuf_stanza"]
	}
	enc, err := dsBytes(encRaw)
	if err != nil {
		return nil, err
	}
	sk, err := dsBytes(m["sk_ciphertext"])
	if err != nil {
		return nil, err
	}
	key := dsIDString(m["supplemental_key"])
	if key == "" {
		key = suppKey
	}
	return &ArchiveProtobuf{
		Encrypted:         enc,
		EncryptionVersion: dsEncryptionVersion(m["encryption_version"]),
		EpochID:           dsIDString(m["epoch_id"]),
		EpochAnonID:       dsIDString(m["epoch_anon_id"]),
		TimestampMS:       dsInt64(m["protobuf_timestamp_ms"]),
		SupplementalKey:   key,
		SupplementalID:    dsIDString(m["supplemental_otid"]),
		KeyCiphertext:     sk,
	}, nil
}

func decodeNativeMinosProtobuf(m map[any]any, suppKey string) (*MinosProtobuf, error) {
	if len(m) == 0 {
		return nil, nil
	}
	enc, err := dsBytes(m["encrypted_protobuf"])
	if err != nil {
		return nil, err
	}
	mekID, err := dsBytes(m["mek_id"])
	if err != nil {
		return nil, err
	}
	signingPK, err := dsBytes(m["transport_sender_signing_pk"])
	if err != nil {
		return nil, err
	}
	sig, err := dsBytes(m["transport_sender_message_signature"])
	if err != nil {
		return nil, err
	}
	ts := dsInt64(m["protobuf_timestamp_ms"])
	if ts == 0 {
		ts = dsInt64(m["protobuf_timestamp"])
	}
	key := dsIDString(m["supplemental_key"])
	if key == "" {
		key = suppKey
	}
	return &MinosProtobuf{
		ActorToken:              dsIDString(m["actor_token"]),
		Encrypted:               enc,
		MEKFBID:                 dsIDString(m["mek_fbid"]),
		MEKID:                   mekID,
		Timestamp:               ts,
		TransportSigningPK:      signingPK,
		Signature:               sig,
		EncryptionVersion:       int(dsInt64(m["message_encryption_version"])),
		MetadataVersion:         int(dsInt64(m["message_metadata_version"])),
		ServerOriginContentType: dsRawJSON(m["server_origin_content_type"]),
		SupplementalKey:         key,
		SupplementalID:          dsIDString(m["supplemental_otid"]),
	}, nil
}

func decodeNativeArchiveMessage(m map[any]any) (*ArchiveMessage, error) {
	if len(m) == 0 {
		return nil, nil
	}
	msg := &ArchiveMessage{
		ID: dsIDString(m["otid"]),
	}
	e2ee := dsMap(m["e2ee_message"])
	if len(e2ee) == 0 {
		return nil, nil
	}
	if echoMap := dsMap(e2ee["echo_message"]); len(echoMap) > 0 {
		rawDoc := echoMap["encrypted_echo_message"]
		if rawDoc == nil {
			rawDoc = echoMap["echo_document_string"]
		}
		docBytes, err := dsBytes(rawDoc)
		if err != nil {
			return nil, err
		}
		echo := &EchoDocument{
			EchoDocumentString: docBytes,
			EncryptionVersion:  dsEncryptionVersion(echoMap["encryption_version"]),
			EpochAnonID:        dsIDString(echoMap["epoch_anon_id"]),
		}
		if epochID := dsIDString(echoMap["epoch_id"]); epochID != "" {
			echo.EpochID = &epochID
		}
		msg.Echo = echo
	}
	if protoMsg := dsMap(e2ee["protobuf_message"]); len(protoMsg) > 0 {
		for _, item := range dsList(protoMsg["attachment_data"]) {
			att := dsMap(item)
			if len(att) == 0 {
				continue
			}
			msg.Attachments = append(msg.Attachments, ArchiveAttachment{
				URL:      dsString(att["attachment_cdn_url"]),
				ObjectID: dsIDString(att["attachment_object_id"]),
			})
		}
		var tags []string
		for _, rawTag := range dsList(protoMsg["message_tags"]) {
			if tag := dsString(rawTag); tag != "" {
				tags = append(tags, tag)
			}
		}
		if encV2 := dsMap(protoMsg["encrypted_protobufs_v2"]); len(encV2) > 0 {
			pbs := &ArchiveProtobufs{
				Tags: tags,
			}
			if top := dsMap(encV2["toplevel_protobuf"]); len(top) > 0 {
				pb, err := decodeNativeArchiveProtobuf(top, "")
				if err != nil {
					return nil, err
				}
				pbs.Message = pb
			}
			if topV2 := dsMap(encV2["toplevel_protobuf_v2"]); len(topV2) > 0 {
				mpb, err := decodeNativeMinosProtobuf(topV2, "")
				if err != nil {
					return nil, err
				}
				pbs.MinosMessage = mpb
			}
			if unenc := dsMap(encV2["toplevel_protobuf_unencrypted"]); len(unenc) > 0 {
				rawUnenc, err := dsBytes(unenc["unencrypted_protobuf"])
				if err != nil {
					return nil, err
				}
				if len(rawUnenc) > 0 {
					pbs.Unencrypted = &struct {
						Message     []byte `json:"unencrypted_protobuf"`
						TimestampMS int64  `json:"protobuf_timestamp_ms,string"`
					}{
						Message:     rawUnenc,
						TimestampMS: dsInt64(unenc["protobuf_timestamp_ms"]),
					}
				}
			}
			for k, v := range dsMap(encV2["supplemental_protobufs"]) {
				if sm := dsMap(v); len(sm) > 0 {
					if spb, err := decodeNativeArchiveProtobuf(sm, dsIDString(k)); err == nil && spb != nil {
						pbs.Supplementals = append(pbs.Supplementals, spb)
					}
				}
			}
			for _, v := range dsList(encV2["supplemental_protobufs"]) {
				if sm := dsMap(v); len(sm) > 0 {
					if spb, err := decodeNativeArchiveProtobuf(sm, ""); err == nil && spb != nil {
						pbs.Supplementals = append(pbs.Supplementals, spb)
					}
				}
			}
			for k, v := range dsMap(encV2["supplemental_protobufs_v2"]) {
				if sm := dsMap(v); len(sm) > 0 {
					if spb, err := decodeNativeMinosProtobuf(sm, dsIDString(k)); err == nil && spb != nil {
						pbs.MinosSupplementals = append(pbs.MinosSupplementals, spb)
					}
				}
			}
			for _, v := range dsList(encV2["supplemental_protobufs_v2"]) {
				if sm := dsMap(v); len(sm) > 0 {
					if spb, err := decodeNativeMinosProtobuf(sm, ""); err == nil && spb != nil {
						pbs.MinosSupplementals = append(pbs.MinosSupplementals, spb)
					}
				}
			}
			msg.Protobufs = pbs
		}
	}
	return msg, nil
}

func decodeNativeMinosKeys(raw map[any]any) ([]*MinosKeyEntry, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	entries := make([]*MinosKeyEntry, 0, len(raw))
	for k, v := range raw {
		km := dsMap(v)
		if len(km) == 0 {
			continue
		}
		data := &MinosKeyData{}
		if mekMap := dsMap(km["minos_mek_info"]); len(mekMap) > 0 {
			mekID, err := dsBytes(mekMap["mek_id"])
			if err != nil {
				return nil, err
			}
			rosterHash, err := dsBytes(mekMap["roster_hash"])
			if err != nil {
				return nil, err
			}
			encryptedMEK, err := dsBytes(mekMap["encrypted_mek"])
			if err != nil {
				return nil, err
			}
			ver := dsInt64(mekMap["encryptionVersion"])
			if ver == 0 {
				ver = dsInt64(mekMap["mek_encryption_version"])
			}
			ts := dsInt64(mekMap["creation_time_sec"])
			if ts == 0 {
				ts = dsInt64(mekMap["mek_creation_timestamp"])
			}
			data.MEKInfo = &MinosMEKInfo{
				ID:                mekID,
				RosterHash:        rosterHash,
				Encrypted:         encryptedMEK,
				CreationTimestamp: ts,
				EncryptionVersion: int(ver),
			}
		}
		if recMap := dsMap(km["minos_recipient_info"]); len(recMap) > 0 {
			epochAnon, err := dsBytes(recMap["epoch_anon_id"])
			if err != nil {
				return nil, err
			}
			epochHead, err := dsBytes(recMap["epoch_head"])
			if err != nil {
				return nil, err
			}
			data.RecipientInfo = &MinosRecipientInfo{
				EpochID:   dsIDString(recMap["epoch_fbid"]),
				EpochAnon: epochAnon,
				EpochHead: epochHead,
			}
		}
		if creatorMap := dsMap(km["mek_creator_info"]); len(creatorMap) > 0 {
			creator := &MinosCreatorInfo{}
			if mk := dsMap(creatorMap["minos_keys"]); len(mk) > 0 {
				authRaw := mk["mailbox_auth_pk"]
				if authRaw == nil {
					authRaw = mk["sender_auth_pk"]
				}
				headRaw := mk["epoch_head"]
				if headRaw == nil {
					headRaw = mk["sender_epoch_head"]
				}
				authPK, err := dsBytes(authRaw)
				if err != nil {
					return nil, err
				}
				epochHead, err := dsBytes(headRaw)
				if err != nil {
					return nil, err
				}
				if len(authPK) > 0 || len(epochHead) > 0 {
					creator.Minos = &struct {
						AuthPublicKey []byte `json:"sender_auth_pk"`
						EpochHead     []byte `json:"sender_epoch_head"`
					}{
						AuthPublicKey: authPK,
						EpochHead:     epochHead,
					}
				}
			}
			if tk := dsMap(creatorMap["transport_keys"]); len(tk) > 0 {
				ephmPK, err := dsBytes(tk["ephm_hpke_pk"])
				if err != nil {
					return nil, err
				}
				ephmSig, err := dsBytes(tk["ephm_signature"])
				if err != nil {
					return nil, err
				}
				signingPK, err := dsBytes(tk["mek_creator_transport_signing_pk"])
				if err != nil {
					return nil, err
				}
				if len(ephmPK) > 0 || len(ephmSig) > 0 || len(signingPK) > 0 {
					creator.Transport = &struct {
						EphemeralPublicKey []byte `json:"ephm_hpke_pk"`
						Signature          []byte `json:"ephm_signature"`
						SigningPublicKey   []byte `json:"mek_creator_transport_signing_pk"`
					}{
						EphemeralPublicKey: ephmPK,
						Signature:          ephmSig,
						SigningPublicKey:   signingPK,
					}
				}
			}
			data.CreatorInfo = creator
		}
		entries = append(entries, &MinosKeyEntry{
			ID:   dsIDString(k),
			Keys: data,
		})
	}
	return entries, nil
}

func decodeNativeEpochEdges(items []any) (*EpochDerivationSet, error) {
	if len(items) == 0 {
		return nil, nil
	}
	edges := make([]EpochEdge, 0, len(items))
	for _, item := range items {
		em := dsMap(item)
		if len(em) == 0 {
			continue
		}
		fromMap := dsMap(em["from_epoch"])
		toMap := dsMap(em["to_epoch"])
		backward, err := dsBytes(em["backward_edge"])
		if err != nil {
			return nil, err
		}
		edge := EpochEdge{
			From: EpochRef{
				ID:     dsIDString(fromMap["epoch_id"]),
				AnonID: dsIDString(fromMap["epoch_anon_id"]),
			},
			To: EpochRef{
				ID:     dsIDString(toMap["epoch_id"]),
				AnonID: dsIDString(toMap["epoch_anon_id"]),
			},
			Backward:        backward,
			FromFingerprint: dsString(em["from_epoch_fingerprint"]),
			ToFingerprint:   dsString(em["to_epoch_fingerprint"]),
		}
		if fwd := dsMap(em["forward_edge"]); len(fwd) > 0 {
			authPK, err := dsBytes(fwd["auth_public_key"])
			if err != nil {
				return nil, err
			}
			entropy, err := dsBytes(fwd["encrypted_entropy"])
			if err != nil {
				return nil, err
			}
			storagePK, err := dsBytes(fwd["epoch_storage_public_key"])
			if err != nil {
				return nil, err
			}
			edge.Forward = &EpochForwardEdge{
				AuthPublicKey:      authPK,
				EncryptedEntropy:   entropy,
				EntropyFingerprint: dsString(fwd["entropy_fingerprint"]),
				StoragePublicKey:   storagePK,
				PSKFingerprint:     dsString(fwd["psk_fingerprint"]),
			}
		}
		edges = append(edges, edge)
	}
	return &EpochDerivationSet{Edges: edges}, nil
}

func (c *Client) fetchMessagesNative(ctx context.Context, device *Device, threadID string, threadKey int64, epochs []string, direction int, timestampMS int64, count int) (*MessageRange, error) {
	if c.NativeTasks == nil {
		return nil, errors.New("native Messenger task connection is unavailable")
	}
	payload, err := json.Marshal(map[string]any{
		"restore_context": map[string]any{
			"act_thread_id":      threadID,
			"request_id":         uuid.NewString(),
			"source":             -1,
			"tam_thread_subtype": 0,
		},
		"success": map[string]any{
			"device_context": map[string]any{
				"device_id":                device.ID,
				"locally_available_epochs": epochs,
				"raw_tokens": map[string]any{
					"mailbox_root_key":       device.MailboxRootKey,
					"ocmf_client_state_blob": device.OCMFClientState,
				},
			},
			"direction":                           direction,
			"include_offset":                      true,
			"is_total_message_visibility_enabled": false,
			"is_unified_message_query":            true,
			"query_num_messages":                  count,
			"reference_timestamp":                 strconv.FormatInt(timestampMS, 10),
			"server_thread_key":                   threadKey,
			"source":                              -1,
		},
	})
	if err != nil {
		return nil, err
	}
	raw, err := c.NativeTasks.ExecuteNativeRawTask(ctx, nativeTaskMessageRangeQuery, "encrypted_backups_restore:"+threadID, string(payload))
	if err != nil {
		return nil, err
	}
	if len(raw) == 0 {
		return nil, errors.New("missing Messenger archive range response")
	}
	calls, err := datascript.ParseCalls(raw)
	if err != nil {
		return nil, fmt.Errorf("failed to parse native archive range response: %w", err)
	}
	for _, call := range calls {
		if call.Procedure != datascript.HandleUnifiedMessagesRestore || len(call.Args) < 13 {
			continue
		}
		if dsInt64(call.Args[5]) != 0 {
			return nil, ErrArchiveDeleted
		} else if dsInt64(call.Args[4]) != 0 {
			return nil, ErrArchiveThreadNotFound
		} else if exc := dsString(call.Args[3]); exc != "" {
			return nil, fmt.Errorf("%w: %s", ErrArchiveRangeRejected, exc)
		}
		result := &MessageRange{
			BackupID: device.BackupID,
		}
		if rangeMap := dsMap(call.Args[1]); len(rangeMap) > 0 {
			result.Range = &MessageRangeInfo{
				HasMoreBefore: dsBoolPtr(rangeMap, "has_more_before"),
				HasMoreAfter:  dsBoolPtr(rangeMap, "has_more_after"),
				Before:        dsInt64(rangeMap["next_message_timestamp_ms_before"]),
				After:         dsInt64(rangeMap["next_message_timestamp_ms_after"]),
			}
		}
		if result.Range == nil || result.Range.HasMoreBefore == nil || result.Range.HasMoreAfter == nil {
			return nil, errors.New("missing Messenger archive pagination")
		}
		for _, item := range dsList(call.Args[0]) {
			msg, err := decodeNativeArchiveMessage(dsMap(item))
			if err != nil {
				return nil, err
			}
			if msg != nil {
				result.Messages = append(result.Messages, msg)
			}
		}
		minosKeys, err := decodeNativeMinosKeys(dsMap(call.Args[11]))
		if err != nil {
			return nil, err
		}
		result.MinosKeys = minosKeys
		epochSet, err := decodeNativeEpochEdges(dsList(call.Args[12]))
		if err != nil {
			return nil, err
		}
		result.Epochs = epochSet
		return result, nil
	}
	return nil, errors.New("missing Messenger archive range response")
}

func (c *Client) resignAttachmentPathNative(ctx context.Context, device *Device, threadID, messageID, objectID, mediaType string, serverTS time.Time) (string, error) {
	if c.NativeTasks == nil {
		return "", errors.New("native Messenger task connection is unavailable")
	}
	payload, err := makeResignPayload(device, threadID, messageID, objectID, mediaType, messageSortOrder(serverTS, messageID))
	if err != nil {
		return "", err
	}
	raw, err := c.NativeTasks.ExecuteNativeRawTask(ctx, nativeTaskAttachmentRestore, "encrypted_backups_attachment_restore", payload)
	if err != nil {
		return "", err
	}
	if len(raw) == 0 {
		return "", errors.New("missing Messenger attachment resign response")
	}
	calls, err := datascript.ParseCalls(raw)
	if err != nil {
		return "", fmt.Errorf("failed to parse native attachment resign response: %w", err)
	}
	for _, call := range calls {
		switch call.Procedure {
		case datascript.UpdateAttachmentCDNURL:
			if len(call.Args) >= 3 && dsIDString(call.Args[0]) == objectID {
				path := dsString(call.Args[2])
				if !strings.HasPrefix(path, "/") || strings.Contains(path, "0_0_0_.enc") {
					return "", errors.New("failed to resign Messenger attachment: invalid path")
				}
				return path, nil
			}
		case datascript.HandleAttachmentRestoreFailure:
			if len(call.Args) >= 4 && dsIDString(call.Args[0]) == objectID {
				return "", fmt.Errorf("failed to resign Messenger attachment: %s", dsString(call.Args[3]))
			}
		}
	}
	return "", errors.New("missing Messenger attachment resign response")
}
