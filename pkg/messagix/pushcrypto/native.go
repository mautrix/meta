package pushcrypto

import (
	"context"
	"crypto/ecdh"
	"crypto/hpke"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/klauspost/compress/zstd"
	"github.com/rs/zerolog"
	"go.mau.fi/util/random"
)

type NativePushKeys struct {
	AESKey         []byte `json:"aes_key"`
	AESKeyID       int64  `json:"aes_key_id"`
	HPKEPrivateKey []byte `json:"hpke_private_key"`
	HPKEKeyID      string `json:"hpke_key_id"`
}

func NewNativePushKeys(userID int64) (*NativePushKeys, error) {
	private, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	return &NativePushKeys{
		AESKey:         random.Bytes(32),
		AESKeyID:       userID<<8 | 1,
		HPKEPrivateKey: private.Bytes(),
		HPKEKeyID:      strconv.FormatInt(time.Now().UnixMilli(), 10),
	}, nil
}

type NativePushData struct {
	PIM          string `json:"pim"`
	Notification string `json:"notification"`
}

type nativePushMetadata struct {
	CipherSuite string `json:"hcs"`
	EncappedKey string `json:"hek"`
	KeyID       string `json:"hki"`
	Compression string `json:"ca"`
}

func (keys *NativePushKeys) Decrypt(ctx context.Context, push *NativePushData) (*DecryptedPushData, error) {
	var meta nativePushMetadata
	if err := json.Unmarshal([]byte(push.PIM), &meta); err != nil {
		return nil, fmt.Errorf("failed to unmarshal push metadata: %w", err)
	} else if meta.CipherSuite == "" || meta.EncappedKey == "" {
		return nil, errors.New("push isn't encrypted")
	} else if keys == nil {
		return nil, errors.New("no native push keys available")
	} else if meta.KeyID != keys.HPKEKeyID {
		return nil, fmt.Errorf("push is encrypted for unknown key %s", meta.KeyID)
	}
	suite, err := strconv.ParseUint(meta.CipherSuite, 16, 64)
	if err != nil {
		return nil, fmt.Errorf("failed to parse cipher suite: %w", err)
	}
	kem, err := hpke.NewKEM(uint16(suite >> 32))
	if err != nil {
		return nil, fmt.Errorf("unsupported push kem: %w", err)
	}
	kdf, err := hpke.NewKDF(uint16(suite >> 48))
	if err != nil {
		return nil, fmt.Errorf("unsupported push kdf: %w", err)
	}
	aead, err := hpke.NewAEAD(uint16(suite >> 16))
	if err != nil {
		return nil, fmt.Errorf("unsupported push aead: %w", err)
	}
	private, err := kem.NewPrivateKey(keys.HPKEPrivateKey)
	if err != nil {
		return nil, fmt.Errorf("failed to parse push private key: %w", err)
	}
	enc, err := base64.StdEncoding.DecodeString(meta.EncappedKey)
	if err != nil {
		return nil, fmt.Errorf("failed to decode encapsulated key: %w", err)
	}
	ciphertext, err := base64.StdEncoding.DecodeString(push.Notification)
	if err != nil {
		return nil, fmt.Errorf("failed to decode push payload: %w", err)
	}
	recipient, err := hpke.NewRecipient(enc, private, kdf, aead, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to set up hpke recipient: %w", err)
	}
	decrypted, err := recipient.Open(nil, ciphertext)
	if err != nil {
		return nil, fmt.Errorf("failed to decrypt push payload: %w", err)
	}
	if meta.Compression == "zstd" {
		decrypted, err = zstdDecoder.DecodeAll(decrypted, nil)
		if err != nil {
			return nil, fmt.Errorf("failed to decompress push payload: %w", err)
		}
	}
	if !json.Valid(decrypted) {
		zerolog.Ctx(ctx).Trace().Bytes("raw_push_data", decrypted).Msg("Decrypted native push data (not JSON?)")
		return nil, errors.New("decrypted push data isn't JSON")
	}
	zerolog.Ctx(ctx).Trace().RawJSON("push_data", decrypted).Msg("Decrypted native push data")
	var payload struct {
		Params map[string]any `json:"params"`
	}
	if err = json.Unmarshal(decrypted, &payload); err != nil {
		return nil, fmt.Errorf("failed to unmarshal decrypted push data: %w", err)
	}
	dpd := &DecryptedPushData{Params: make(map[string]string, len(payload.Params))}
	for key, value := range payload.Params {
		if str, ok := value.(string); ok {
			dpd.Params[key] = str
		}
	}
	dpd.MessageID = dpd.Params["n"]
	return dpd, nil
}

var zstdDecoder, _ = zstd.NewReader(nil, zstd.WithDecoderConcurrency(1))
