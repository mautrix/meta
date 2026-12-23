package securehistory

import (
	"context"
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/gtank/ristretto255"
)

type resignIdentifiers struct {
	OTID            string  `json:"otid"`
	ServerThreadKey *string `json:"server_thread_key"`
	Timestamp       string  `json:"timestamp"`
}

type resignTokens struct {
	MailboxRootKey  []byte `json:"mailbox_root_key"`
	OCMFClientState []byte `json:"ocmf_client_state_blob"`
}

type resignPayload struct {
	AccessTokenSecret             *string           `json:"access_token_secret"`
	AttachmentIndexKey            []byte            `json:"attachment_index_key"`
	BackupEntFBID                 int               `json:"backup_ent_fbid"`
	BackupID                      string            `json:"backup_id"`
	DeliveryObjectID              string            `json:"delivery_object_id"`
	DeviceID                      json.Number       `json:"device_id"`
	IsOpenEB                      int               `json:"isOpenEB"`
	MailboxPartialID              []byte            `json:"mailbox_partial_id"`
	MediaType                     string            `json:"media_type"`
	MessagePartialID              []byte            `json:"message_partial_id"`
	PrimaryKeySecret              *string           `json:"primary_key_secret"`
	ProductType                   string            `json:"product_type"`
	RawIdentifiers                resignIdentifiers `json:"raw_identifiers"`
	RawTokens                     resignTokens      `json:"raw_tokens"`
	SaltPartialAccessToken        []byte            `json:"salt_partial_access_token"`
	SaltPartialAttachmentIndexKey []byte            `json:"salt_partial_attachment_index_key"`
	SaltPartialID                 []byte            `json:"salt_partial_id"`
	SortKey                       string            `json:"sort_key"`
	ThreadID                      string            `json:"thread_id"`
	ThreadPartialID               []byte            `json:"thread_partial_id"`
}

type resignResponse struct {
	Backup *struct {
		Mailbox *struct {
			Paths []struct {
				InstanceKey      string `json:"instance_key"`
				Path             string `json:"path"`
				ExceptionMessage string `json:"exception_message"`
				ExceptionEnum    string `json:"exception_enum"`
			} `json:"batch_resigned_attachment_cdn_url"`
		} `json:"mailbox"`
	} `json:"messenger_default_encrypted_backup"`
}

func ocmfMap(state *ristretto255.Scalar, scope, value string) ([]byte, error) {
	mac := hmac.New(sha256.New, []byte(scope))
	mac.Write([]byte(value))
	hash := sha512.Sum512(mac.Sum(nil))
	point, err := ristretto255.NewIdentityElement().SetUniformBytes(hash[:])
	if err != nil {
		return nil, err
	}
	return ristretto255.NewIdentityElement().ScalarMult(state, point).Bytes(), nil
}

func encryptSortKey(mailboxRootKey []byte, threadID string, sortOrderMS int64) (string, error) {
	var sortKey [8]byte
	binary.BigEndian.PutUint64(sortKey[:], uint64(sortOrderMS))
	if sortOrderMS < 0 || sortKey[0] != 0 || sortKey[1] != 0 {
		return "", errors.New("invalid Messenger archive sort key")
	}
	plaintext := sortKey[2:]
	key, err := hkdf.Key(sha256.New, mailboxRootKey, make([]byte, 10), "thread_ope_key_"+threadID, 32)
	if err != nil {
		return "", err
	}
	ciphertext := []byte{1}
	for i, char := range plaintext {
		info := make([]byte, 1+len(plaintext))
		info[0] = byte(i)
		copy(info[1:], plaintext[:i])
		block, err := hkdf.Key(sha256.New, key, nil, string(info), 16)
		if err != nil {
			return "", err
		}
		carry := int(char)
		for j := len(block) - 1; j >= 0; j-- {
			sum := int(block[j]) + carry
			block[j] = byte(sum)
			carry = sum >> 8
		}
		ciphertext = append(ciphertext, block...)
	}
	return strings.ToUpper(hex.EncodeToString(ciphertext)), nil
}

func messageSortOrder(serverTS time.Time, messageID string) int64 {
	sortOrder := serverTS.Unix() * 1000
	if otid, err := strconv.ParseInt(messageID, 10, 64); err == nil {
		if ms := int64(uint64(otid)>>22) & (1<<41 - 1); ms > 0 {
			sortOrder += ms % 100000 / 100
		}
	}
	return sortOrder
}

func makeResignPayload(device *Device, threadID, messageID, objectID, mediaType string, sortOrderMS int64) (string, error) {
	if _, err := strconv.ParseUint(device.ID, 10, 64); err != nil {
		return "", errors.New("invalid Messenger archive device ID")
	}
	state, err := ristretto255.NewScalar().SetCanonicalBytes(device.OCMFClientState)
	if err != nil {
		return "", errors.New("invalid Messenger backup OCMF state")
	}
	attachmentKey, err := json.Marshal([]string{device.BackupID, objectID})
	if err != nil {
		return "", err
	}
	accessTokenKey, err := json.Marshal([]string{messageID, objectID})
	if err != nil {
		return "", err
	}
	payload := resignPayload{
		BackupEntFBID:    -8,
		BackupID:         device.BackupID,
		DeliveryObjectID: objectID,
		DeviceID:         json.Number(device.ID),
		MediaType:        mediaType,
		ProductType:      "msgr",
		RawIdentifiers: resignIdentifiers{
			OTID:      messageID,
			Timestamp: strconv.FormatInt(sortOrderMS, 10),
		},
		RawTokens: resignTokens{
			MailboxRootKey:  device.MailboxRootKey,
			OCMFClientState: device.OCMFClientState,
		},
		ThreadID: threadID,
	}
	for _, field := range []struct {
		out          *[]byte
		scope, value string
	}{
		{&payload.AttachmentIndexKey, "attachment_key_scope", string(attachmentKey)},
		{&payload.MailboxPartialID, "mailbox_id_scope", device.BackupID},
		{&payload.MessagePartialID, "message_id_scope", messageID},
		{&payload.SaltPartialID, "attachment_token_salt_scope", messageID},
		{&payload.SaltPartialAttachmentIndexKey, "attachment_key_salt_scope", string(attachmentKey)},
		{&payload.SaltPartialAccessToken, "attachment_token_salt_scope", string(accessTokenKey)},
		{&payload.ThreadPartialID, "thread_id_scope", threadID},
	} {
		if *field.out, err = ocmfMap(state, field.scope, field.value); err != nil {
			return "", err
		}
	}
	if payload.SortKey, err = encryptSortKey(device.MailboxRootKey, threadID, sortOrderMS); err != nil {
		return "", err
	}
	data, err := json.Marshal(&payload)
	return string(data), err
}

func (c *Client) ResignAttachmentPath(ctx context.Context, device *Device, threadID, messageID, objectID, mediaType string, serverTS time.Time) (string, error) {
	if device == nil || device.ID == "" || device.BackupID == "" || len(device.MailboxRootKey) == 0 || len(device.OCMFClientState) == 0 {
		return "", errors.New("archive device is not enrolled")
	} else if threadID == "" || messageID == "" || objectID == "" || mediaType == "" {
		return "", errors.New("missing Messenger archive attachment metadata")
	}
	if c.Native {
		return c.resignAttachmentPathNative(ctx, device, threadID, messageID, objectID, mediaType, serverTS)
	}
	payload, err := makeResignPayload(device, threadID, messageID, objectID, mediaType, messageSortOrder(serverTS, messageID))
	if err != nil {
		return "", err
	}
	response, err := request[resignResponse](ctx, c.HTTP, "EBBatchRequestResignCdnUrlQuery", "viewer", map[string]any{
		"request": []map[string]string{{
			"instance_key": objectID,
			"payload":      payload,
		}},
	})
	if err != nil {
		return "", err
	} else if response == nil || response.Backup == nil || response.Backup.Mailbox == nil {
		return "", errors.New("missing Messenger attachment resign response")
	}
	for _, resigned := range response.Backup.Mailbox.Paths {
		if resigned.InstanceKey != objectID {
			continue
		} else if !strings.HasPrefix(resigned.Path, "/") || strings.Contains(resigned.Path, "0_0_0_.enc") {
			return "", fmt.Errorf("failed to resign Messenger attachment: %s %s", resigned.ExceptionEnum, resigned.ExceptionMessage)
		}
		return resigned.Path, nil
	}
	return "", errors.New("missing Messenger attachment resign response")
}
