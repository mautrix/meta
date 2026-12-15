package connector

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/rs/zerolog"
	"go.mau.fi/whatsmeow"
	armadillo "go.mau.fi/whatsmeow/proto"
	"go.mau.fi/whatsmeow/proto/waArmadilloApplication"
	"go.mau.fi/whatsmeow/proto/waCommon"
	"go.mau.fi/whatsmeow/proto/waConsumerApplication"
	"go.mau.fi/whatsmeow/proto/waMsgApplication"
	waTypes "go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/util/keys"
	"google.golang.org/protobuf/proto"

	"go.mau.fi/mautrix-meta/pkg/messagix/httpclient"
	"go.mau.fi/mautrix-meta/pkg/messagix/securehistory"
	"go.mau.fi/mautrix-meta/pkg/messagix/types"
	"go.mau.fi/mautrix-meta/pkg/metaid"
)

const (
	historyUploadTimeout     = 2 * time.Minute
	historyUploadBatchSize   = 10
	historyUploadKeyTTL      = time.Hour
	historyUploadMaxFailures = 3
	historyUploadMaxBackoff  = time.Hour
)

func marshalSentFBMessage(message armadillo.RealMessageApplicationSub, metadata *waMsgApplication.MessageApplication_Metadata) ([]byte, error) {
	var subproto waMsgApplication.MessageApplication_SubProtocolPayload
	subproto.FutureProof = waCommon.FutureProofBehavior_PLACEHOLDER.Enum()
	switch typedMsg := message.(type) {
	case *waConsumerApplication.ConsumerApplication:
		payload, err := proto.Marshal(typedMsg)
		if err != nil {
			return nil, err
		}
		subproto.SubProtocol = &waMsgApplication.MessageApplication_SubProtocolPayload_ConsumerMessage{
			ConsumerMessage: &waCommon.SubProtocol{Payload: payload, Version: proto.Int32(whatsmeow.FBConsumerMessageVersion)},
		}
	case *waArmadilloApplication.Armadillo:
		payload, err := proto.Marshal(typedMsg)
		if err != nil {
			return nil, err
		}
		subproto.SubProtocol = &waMsgApplication.MessageApplication_SubProtocolPayload_Armadillo{
			Armadillo: &waCommon.SubProtocol{Payload: payload, Version: proto.Int32(whatsmeow.FBArmadilloMessageVersion)},
		}
	default:
		return nil, fmt.Errorf("unsupported message type %T", message)
	}
	return proto.Marshal(&waMsgApplication.MessageApplication{
		Payload: &waMsgApplication.MessageApplication_Payload{
			Content: &waMsgApplication.MessageApplication_Payload_SubProtocol{SubProtocol: &subproto},
		},
		Metadata: metadata,
	})
}

func (m *MetaClient) uploadSentMessageToHistory(
	ctx context.Context,
	chat waTypes.JID,
	messageID string,
	deletedID string,
	message armadillo.RealMessageApplicationSub,
	metadata *waMsgApplication.MessageApplication_Metadata,
) {
	if !m.canBackfillEncrypted() || !m.LoginMeta.Platform.IsMessenger() || chat.Server != waTypes.MessengerServer || metadata == nil || len(metadata.GetFrankingKey()) == 0 {
		return
	} else if metadata.GetChatEphemeralSetting().GetEphemeralExpiration() > 0 {
		return
	}
	client, historyDevice, waDevice := m.Client, m.historyDevice(), m.WADevice
	if client == nil || historyDevice == nil || waDevice == nil || waDevice.IdentityKey == nil {
		return
	}
	historyClient := client.GetSecureHistoryClient()
	if historyClient.AppID == "" {
		return
	}
	msg, err := m.newHistoryUploadMessage(historyDevice.BackupID, waDevice.IdentityKey, chat, messageID, deletedID, message, metadata)
	if err != nil {
		zerolog.Ctx(ctx).Warn().Err(err).Msg("Failed to prepare sent message for encrypted history")
		return
	}
	m.historyUploads.enqueue(
		m.UserLogin.Log.With().Str("action", "upload messages to encrypted history").Logger().WithContext(m.Main.Bridge.BackgroundCtx),
		historyClient,
		&historyUpload{msg: msg},
	)
}

func (m *MetaClient) newHistoryUploadMessage(
	backupID string,
	identity *keys.KeyPair,
	chat waTypes.JID,
	messageID string,
	deletedID string,
	message armadillo.RealMessageApplicationSub,
	metadata *waMsgApplication.MessageApplication_Metadata,
) (*securehistory.MinosSentMessage, error) {
	otherUserID, err := strconv.ParseInt(chat.User, 10, 64)
	if err != nil {
		return nil, fmt.Errorf("invalid chat ID: %w", err)
	}
	otid, err := strconv.ParseInt(messageID, 10, 64)
	if err != nil {
		return nil, fmt.Errorf("invalid message ID: %w", err)
	}
	transportBytes, err := marshalSentFBMessage(message, metadata)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal sent message: %w", err)
	}
	franking := hmac.New(sha256.New, metadata.GetFrankingKey())
	franking.Write(transportBytes)
	return &securehistory.MinosSentMessage{
		BackupID:       backupID,
		SenderID:       metaid.ParseUserLoginID(m.UserLogin.ID),
		OtherUserID:    otherUserID,
		MessageID:      messageID,
		DeletedID:      deletedID,
		TimestampMS:    otid >> 22,
		TransportBytes: transportBytes,
		FrankingTag:    franking.Sum(nil),
		IdentityPriv:   identity.Priv,
		IdentityPub:    identity.Pub,
	}, nil
}

type historyUpload struct {
	msg     *securehistory.MinosSentMessage
	retried bool
}

type cachedMinosRecipient struct {
	recipient *securehistory.MinosRecipient
	expires   time.Time
}

type historyUploadQueue struct {
	lock        sync.Mutex
	client      *securehistory.Client
	items       []*historyUpload
	wake        chan struct{}
	stop        context.CancelFunc
	keys        map[int64]cachedMinosRecipient
	failures    int
	pausedUntil time.Time
	disabled    bool
}

func (q *historyUploadQueue) enqueue(ctx context.Context, client *securehistory.Client, item *historyUpload) {
	q.lock.Lock()
	defer q.lock.Unlock()
	if q.client != nil && *q.client != *client {
		q.stopLocked()
	}
	if q.disabled || time.Now().Before(q.pausedUntil) {
		return
	}
	q.items = append(q.items, item)
	if q.stop == nil {
		ctx, q.stop = context.WithCancel(ctx)
		q.client = client
		q.wake = make(chan struct{}, 1)
		go q.run(ctx, client, q.wake)
	}
	select {
	case q.wake <- struct{}{}:
	default:
	}
}

func (q *historyUploadQueue) Stop() {
	q.lock.Lock()
	defer q.lock.Unlock()
	q.stopLocked()
}

func (q *historyUploadQueue) stopLocked() {
	q.client = nil
	if q.stop != nil {
		q.stop()
		q.stop = nil
	}
	q.items = nil
	q.failures = 0
	q.pausedUntil = time.Time{}
	q.disabled = false
}

func (q *historyUploadQueue) run(ctx context.Context, client *securehistory.Client, wake <-chan struct{}) {
	for {
		if batch := q.next(ctx); batch != nil {
			q.upload(ctx, client, batch)
			continue
		}
		select {
		case <-wake:
		case <-ctx.Done():
			return
		}
	}
}

func (q *historyUploadQueue) next(ctx context.Context) []*historyUpload {
	q.lock.Lock()
	defer q.lock.Unlock()
	if ctx.Err() != nil || len(q.items) == 0 {
		return nil
	}
	n := 1
	for n < len(q.items) && n < historyUploadBatchSize && q.items[n].msg.DeletedID == "" {
		n++
	}
	batch := slices.Clone(q.items[:n])
	clear(q.items[:n])
	q.items = q.items[n:]
	return batch
}

func (q *historyUploadQueue) upload(ctx context.Context, client *securehistory.Client, batch []*historyUpload) {
	log := zerolog.Ctx(ctx)
	reqCtx, cancel := context.WithTimeout(ctx, historyUploadTimeout)
	defer cancel()
	userIDs := make([]int64, 0, len(batch)*2)
	for _, item := range batch {
		userIDs = append(userIDs, item.msg.SenderID, item.msg.OtherUserID)
	}
	recipients, err := q.getRecipients(reqCtx, client, userIDs)
	if err != nil {
		q.handleFailure(ctx, err)
		return
	}
	msgs := make([]*securehistory.MinosSentMessage, len(batch))
	for i, item := range batch {
		item.msg.Recipients = nil
		if recipient := recipients[item.msg.SenderID]; recipient != nil {
			item.msg.Recipients = append(item.msg.Recipients, *recipient)
		}
		if recipient := recipients[item.msg.OtherUserID]; recipient != nil && item.msg.OtherUserID != item.msg.SenderID {
			item.msg.Recipients = append(item.msg.Recipients, *recipient)
		}
		msgs[i] = item.msg
	}
	result, err := client.UploadSentMessages(reqCtx, msgs)
	if err != nil {
		q.handleFailure(ctx, err)
		return
	}
	var retry []*historyUpload
	for i, err := range result.Errors {
		switch {
		case result.KeysOutdated && !batch[i].retried && !errors.Is(err, securehistory.ErrMissingOwnMinosKey):
			batch[i].retried = true
			retry = append(retry, batch[i])
			log.Debug().AnErr("upload_error", err).Str("message_id", msgs[i].MessageID).Msg("Retrying encrypted history upload with refreshed keys")
		case errors.Is(err, securehistory.ErrMissingOwnMinosKey):
			log.Debug().Str("message_id", msgs[i].MessageID).Msg("Not uploading sent message to encrypted history without own Minos key")
		case err != nil:
			log.Warn().Err(err).Str("message_id", msgs[i].MessageID).Msg("Failed to upload sent message to encrypted history")
		default:
			log.Debug().Str("message_id", msgs[i].MessageID).Msg("Uploaded sent message to encrypted history")
		}
	}
	q.lock.Lock()
	defer q.lock.Unlock()
	if ctx.Err() != nil {
		return
	}
	if slices.Contains(result.Errors, nil) {
		q.failures = 0
	}
	if result.KeysOutdated {
		for _, userID := range userIDs {
			delete(q.keys, userID)
		}
		if len(retry) > 0 {
			q.items = append(retry, q.items...)
		}
	}
}

func (q *historyUploadQueue) getRecipients(ctx context.Context, client *securehistory.Client, userIDs []int64) (map[int64]*securehistory.MinosRecipient, error) {
	now := time.Now()
	recipients := make(map[int64]*securehistory.MinosRecipient, len(userIDs))
	var missing []int64
	q.lock.Lock()
	for _, userID := range userIDs {
		if cached, ok := q.keys[userID]; ok && now.Before(cached.expires) {
			recipients[userID] = cached.recipient
		} else if !slices.Contains(missing, userID) {
			missing = append(missing, userID)
		}
	}
	q.lock.Unlock()
	if len(missing) == 0 {
		return recipients, nil
	}
	fetched, err := client.FetchMinosRecipients(ctx, missing...)
	if err != nil {
		return nil, err
	}
	q.lock.Lock()
	defer q.lock.Unlock()
	if q.keys == nil {
		q.keys = make(map[int64]cachedMinosRecipient)
	}
	for _, userID := range missing {
		var recipient *securehistory.MinosRecipient
		participantID := strconv.FormatInt(userID, 10)
		for i := range fetched {
			if fetched[i].ParticipantID == participantID {
				recipient = &fetched[i]
				break
			}
		}
		q.keys[userID] = cachedMinosRecipient{recipient: recipient, expires: now.Add(historyUploadKeyTTL)}
		recipients[userID] = recipient
	}
	return recipients, nil
}

func (q *historyUploadQueue) handleFailure(ctx context.Context, err error) {
	q.lock.Lock()
	defer q.lock.Unlock()
	if ctx.Err() != nil {
		return
	}
	log := zerolog.Ctx(ctx)
	var gqlErr *types.GraphQLError
	if errors.Is(err, httpclient.ErrTokenInvalidated) || errors.Is(err, types.ErrPleaseLogIn) || isMetaAccountError(err) || (errors.As(err, &gqlErr) && gqlErr.RequiresReauth) {
		q.disabled = true
		q.items = nil
		log.Warn().Err(err).Msg("Stopping encrypted history uploads after authentication error")
		return
	}
	q.failures++
	if q.failures < historyUploadMaxFailures {
		log.Warn().Err(err).Msg("Failed to upload sent messages to encrypted history")
		return
	}
	backoff := min(time.Minute<<min(q.failures-historyUploadMaxFailures, 6), historyUploadMaxBackoff)
	q.pausedUntil = time.Now().Add(backoff)
	q.items = nil
	log.Warn().Err(err).Int("failures", q.failures).Stringer("backoff", backoff).Msg("Pausing encrypted history uploads after repeated failures")
}
