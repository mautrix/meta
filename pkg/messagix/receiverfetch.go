package messagix

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"sync"
	"time"

	"github.com/rs/zerolog"

	"go.mau.fi/mautrix-meta/pkg/messagix/graphql"
	"go.mau.fi/mautrix-meta/pkg/messagix/receiverfetch"
	"go.mau.fi/mautrix-meta/pkg/messagix/types"
	"go.mau.fi/mautrix-meta/pkg/messagix/useragent"
)

const (
	receiverFetchProjectName         = "LS_MediaReceiverFetch"
	receiverFetchConfigRefreshMargin = 12 * time.Hour
)

var errReceiverFetchConfigNotFound = errors.New("acs config not found")

type receiverFetchToken struct {
	configID      string
	credential    string
	tag           string
	remainingUses int
	expiresAt     time.Time
}

type receiverFetchConfig struct {
	id        string
	maxEvals  int
	uses      int
	tokenTTL  time.Duration
	expiresAt time.Time
}

type receiverFetchState struct {
	sync.Mutex
	keyID        byte
	publicKey    []byte
	keyExpiresAt time.Time
	config       *receiverFetchConfig
	tokens       []*receiverFetchToken
	media        map[string]*ReceiverFetchMedia
}

type ReceiverFetchMedia struct {
	URL       string
	MimeType  string
	Width     int
	Height    int
	expiresAt time.Time
}

type receiverFetchOHAIConfigs struct {
	Configurations struct {
		Configs []struct {
			KeyID     json.Number `json:"key_id"`
			PublicKey string      `json:"public_key"`
			KEMID     json.Number `json:"kem_id"`
			KDFID     json.Number `json:"kdf_id"`
			AEADID    json.Number `json:"aead_id"`
			ExpiresAt json.Number `json:"expiration_date"`
		} `json:"ohai_configs"`
	} `json:"xfb_ohai_configurations"`
}

type receiverFetchACSConfig struct {
	Config struct {
		ID              string      `json:"id"`
		CipherSuite     json.Number `json:"cipher_suite"`
		MaxEvals        json.Number `json:"max_evals"`
		RedemptionLimit json.Number `json:"redemption_limit"`
		ExpiresAt       json.Number `json:"expire_time"`
		TokenTTL        json.Number `json:"token_ttl"`
	} `json:"acs_config"`
}

type receiverFetchIssueVariables struct {
	ProjectName    string         `json:"projectName"`
	Message        map[string]any `json:"message"`
	ConfigID       string         `json:"configId"`
	UseTypedResult bool           `json:"useTypedResult"`
}

type receiverFetchACSEvaluation struct {
	Data string `json:"data"`
}

type receiverFetchACSIssue struct {
	Result struct {
		Success     bool   `json:"success"`
		ErrorCode   string `json:"error_code"`
		Credentials struct {
			Evaluations []receiverFetchACSEvaluation `json:"evaluation"`
		} `json:"credentials"`
	} `json:"xfb_messaging_acs_issue_with_result"`
}

type receiverFetchNativeACSIssue struct {
	Result *struct {
		Evaluations []receiverFetchACSEvaluation `json:"evaluation"`
	} `json:"xfb_messaging_acs_issue"`
}

type receiverFetchMediaResponse struct {
	Media *struct {
		URL       string      `json:"cdn_url"`
		ExpiresAt json.Number `json:"expiration_timestamp_ms"`
		MimeType  string      `json:"mime_type"`
		Width     json.Number `json:"width"`
		Height    json.Number `json:"height"`
	} `json:"media_receiver_fetch_deidentified"`
}

func receiverFetchInt(number json.Number) int64 {
	value, err := number.Int64()
	if err != nil {
		return 0
	}
	return value
}

func parseReceiverFetchResponse(data []byte, result any) error {
	var envelope graphql.Response[json.RawMessage]
	if err := json.Unmarshal(data, &envelope); err != nil {
		return fmt.Errorf("failed to parse response: %w", err)
	} else if err = envelope.AsError(); err != nil {
		return err
	} else if len(envelope.Data) == 0 || bytes.Equal(envelope.Data, []byte("null")) {
		return fmt.Errorf("response didn't contain data")
	}
	return json.Unmarshal(envelope.Data, result)
}

func (c *Client) makeGraphQLRequest(ctx context.Context, name string, variables, result any) error {
	_, data, err := c.http.MakeGraphQLRequest(ctx, name, variables)
	if err != nil {
		return err
	}
	return parseReceiverFetchResponse(data, result)
}

func (c *Client) refreshReceiverFetchKey(ctx context.Context) (bool, error) {
	if time.Now().Add(time.Minute).Before(c.receiverFetch.keyExpiresAt) {
		return false, nil
	}
	queryName := "OhaiWebPublicKeyConfigQuery"
	if c.UseNativeTransport() {
		queryName = "FBMessagingOHAIConfigsQuery"
	}
	var data receiverFetchOHAIConfigs
	if err := c.makeGraphQLRequest(ctx, queryName, struct{}{}, &data); err != nil {
		return true, err
	}
	for _, key := range data.Configurations.Configs {
		expiresAt := time.Unix(receiverFetchInt(key.ExpiresAt), 0)
		id := receiverFetchInt(key.KeyID)
		if !time.Now().Add(time.Minute).Before(expiresAt) || id < 0 || id > 255 ||
			receiverFetchInt(key.KEMID) != 32 || receiverFetchInt(key.KDFID) != 1 || receiverFetchInt(key.AEADID) != 1 {
			continue
		}
		publicKey, err := hex.DecodeString(key.PublicKey)
		if err != nil {
			return true, fmt.Errorf("invalid ohai public key: %w", err)
		}
		c.receiverFetch.keyID = byte(id)
		c.receiverFetch.publicKey = publicKey
		c.receiverFetch.keyExpiresAt = expiresAt
		return true, nil
	}
	return true, fmt.Errorf("no supported, valid ohai key in response")
}

func (c *Client) fetchReceiverFetchConfig(ctx context.Context) (*receiverFetchConfig, error) {
	queryName := "MessagingWebACSGraphQLServerProviderConfigQuery"
	variables := map[string]string{"project_name": receiverFetchProjectName}
	if c.UseNativeTransport() {
		queryName = "ACSConfigQuery"
		variables = map[string]string{"projectName": receiverFetchProjectName}
	}
	var data receiverFetchACSConfig
	if err := c.makeGraphQLRequest(ctx, queryName, variables, &data); err != nil {
		return nil, err
	}
	config := &receiverFetchConfig{
		id:        data.Config.ID,
		maxEvals:  int(receiverFetchInt(data.Config.MaxEvals)),
		uses:      int(receiverFetchInt(data.Config.RedemptionLimit)),
		tokenTTL:  time.Duration(receiverFetchInt(data.Config.TokenTTL)) * time.Second,
		expiresAt: time.Unix(receiverFetchInt(data.Config.ExpiresAt), 0),
	}
	if config.id == "" || receiverFetchInt(data.Config.CipherSuite) != 1 || config.maxEvals <= 0 || config.uses <= 0 {
		return nil, fmt.Errorf("invalid or unsupported acs configuration")
	}
	return config, nil
}

func (c *Client) loadReceiverFetchConfig(ctx context.Context) (*receiverFetchConfig, error) {
	cached := c.receiverFetch.config
	if cached != nil && time.Now().Add(receiverFetchConfigRefreshMargin).Before(cached.expiresAt) {
		return cached, nil
	}
	config, err := c.fetchReceiverFetchConfig(ctx)
	if err != nil {
		if cached != nil && time.Now().Before(cached.expiresAt) {
			return cached, nil
		}
		return nil, err
	}
	c.receiverFetch.config = config
	return config, nil
}

func (c *Client) requestReceiverFetchTokens(ctx context.Context, config *receiverFetchConfig) ([]*receiverFetchToken, error) {
	nonces := make([]*receiverfetch.Nonce, config.maxEvals)
	issueElements := make([]map[string]string, config.maxEvals)
	for i := range nonces {
		nonce, blinded := receiverfetch.BlindNonce()
		nonces[i] = nonce
		issueElements[i] = map[string]string{"issue_data": blinded}
	}
	var evaluations []receiverFetchACSEvaluation
	if c.UseNativeTransport() {
		var issue receiverFetchNativeACSIssue
		if err := c.makeGraphQLRequest(ctx, "FBMessagingACSIssueQuery", map[string]any{
			"projectName": receiverFetchProjectName,
			"message": map[string]any{
				"issue_element": issueElements,
				"request_proof": false,
			},
			"configId": config.id,
		}, &issue); err != nil {
			var gqlErr *types.GraphQLError
			var errResp *types.ErrorResponse
			if (errors.As(err, &gqlErr) && gqlErr.Code == 1675030) || (errors.As(err, &errResp) && errResp.ErrorCode == 1675030) {
				return nil, fmt.Errorf("%w: %w", errReceiverFetchConfigNotFound, err)
			}
			return nil, err
		} else if issue.Result == nil {
			return nil, errReceiverFetchConfigNotFound
		}
		evaluations = issue.Result.Evaluations
	} else {
		var issue receiverFetchACSIssue
		if err := c.makeGraphQLRequest(ctx, "MessagingWebACSGraphQLServerProviderTokenIssuanceQuery", receiverFetchIssueVariables{
			ProjectName: receiverFetchProjectName,
			Message: map[string]any{
				"issue_element": issueElements,
				"request_proof": false,
			},
			ConfigID:       config.id,
			UseTypedResult: true,
		}, &issue); err != nil {
			return nil, err
		} else if !issue.Result.Success {
			if issue.Result.ErrorCode == "CONFIG_NOT_FOUND" {
				return nil, errReceiverFetchConfigNotFound
			}
			return nil, fmt.Errorf("acs issuance failed with error code %s", issue.Result.ErrorCode)
		}
		evaluations = issue.Result.Credentials.Evaluations
	}
	if len(evaluations) != len(nonces) {
		return nil, fmt.Errorf("got %d acs evaluations for %d nonces", len(evaluations), len(nonces))
	}
	expiresAt := config.expiresAt
	if config.tokenTTL > 0 {
		expiresAt = time.Now().Add(config.tokenTTL)
	}
	tokens := make([]*receiverFetchToken, len(nonces))
	for i, evaluation := range evaluations {
		var evaluated struct {
			Data string `json:"evaluation_data"`
		}
		if err := json.Unmarshal([]byte(evaluation.Data), &evaluated); err != nil {
			return nil, fmt.Errorf("failed to parse acs evaluation: %w", err)
		}
		credential, tag, err := nonces[i].Redeem(evaluated.Data)
		if err != nil {
			return nil, err
		}
		tokens[i] = &receiverFetchToken{
			configID:      config.id,
			credential:    credential,
			tag:           tag,
			remainingUses: config.uses,
			expiresAt:     expiresAt,
		}
	}
	return tokens, nil
}

func (c *Client) issueReceiverFetchTokens(ctx context.Context) error {
	config, err := c.loadReceiverFetchConfig(ctx)
	if err != nil {
		return err
	}
	tokens, err := c.requestReceiverFetchTokens(ctx, config)
	if errors.Is(err, errReceiverFetchConfigNotFound) {
		c.receiverFetch.config = nil
		newConfig, cfgErr := c.loadReceiverFetchConfig(ctx)
		if cfgErr != nil {
			return cfgErr
		} else if newConfig.id == config.id {
			return err
		}
		tokens, err = c.requestReceiverFetchTokens(ctx, newConfig)
	}
	if err != nil {
		return err
	}
	c.receiverFetch.tokens = tokens
	return nil
}

func (c *Client) cachedReceiverFetchToken() *receiverFetchToken {
	for len(c.receiverFetch.tokens) > 0 {
		token := c.receiverFetch.tokens[0]
		if token.remainingUses > 0 && time.Now().Add(time.Minute).Before(token.expiresAt) {
			return token
		}
		c.receiverFetch.tokens = c.receiverFetch.tokens[1:]
	}
	return nil
}

func (c *Client) getReceiverFetchToken(ctx context.Context) (token *receiverFetchToken, issued bool, err error) {
	token = c.cachedReceiverFetchToken()
	if token == nil {
		issued = true
		if err = c.issueReceiverFetchTokens(ctx); err != nil {
			return
		} else if token = c.cachedReceiverFetchToken(); token == nil {
			err = fmt.Errorf("no redeemable acs token issued")
			return
		}
	}
	token.remainingUses--
	return
}

func (c *Client) FetchReceiverFetchMedia(ctx context.Context, receiverFetchID string) (media *ReceiverFetchMedia, err error) {
	if c == nil {
		return nil, ErrClientIsNil
	}
	c.receiverFetch.Lock()
	defer c.receiverFetch.Unlock()
	var cached, issuedTokens, fetchedKey bool
	defer func() {
		zerolog.Ctx(ctx).Info().Err(err).
			Str("receiver_fetch_id", receiverFetchID).
			Bool("cached", cached).
			Bool("issued_tokens", issuedTokens).
			Bool("fetched_key", fetchedKey).
			Msg("Fetched receiver fetch sticker")
	}()
	if media = c.receiverFetch.media[receiverFetchID]; media != nil && time.Now().Before(media.expiresAt) {
		cached = true
		return media, nil
	}
	var token *receiverFetchToken
	token, issuedTokens, err = c.getReceiverFetchToken(ctx)
	if err != nil {
		return nil, err
	}
	fetchedKey, err = c.refreshReceiverFetchKey(ctx)
	if err != nil {
		return nil, err
	}
	var doc graphql.GraphQLDoc
	var innerURL string
	var form url.Values
	if c.UseNativeTransport() {
		doc = graphql.GraphQLDocs["MSGRMediaReceiverFetchDeidentifiedQueryAndroid"]
		variables, _ := json.Marshal(map[string]string{"receiver_fetch_id": receiverFetchID})
		innerURL = "https://graph.facebook.com/graphql"
		form = url.Values{
			"client_doc_id":            {doc.ClientDocID},
			"fb_api_caller_class":      {doc.CallerClass},
			"fb_api_req_friendly_name": {doc.FriendlyName},
			"format":                   {"json"},
			"method":                   {"post"},
			"pretty":                   {"false"},
			"server_timestamps":        {"true"},
			"variables":                {string(variables)},
		}
	} else {
		doc = graphql.GraphQLDocs["MSGRMediaReceiverFetchDeidentifiedQuery"]
		variables, _ := json.Marshal(map[string]string{"receiverFetchId": receiverFetchID})
		innerURL = "https://www.facebook.com/api/graphql"
		form = url.Values{
			"doc_id":                   {doc.DocID},
			"fb_api_caller_class":      {doc.CallerClass},
			"fb_api_req_friendly_name": {doc.FriendlyName},
			"variables":                {string(variables)},
		}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, innerURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("X-FB-Friendly-Name", doc.FriendlyName)
	if c.UseNativeTransport() {
		req.Header.Set("Authorization", "OAuth "+useragent.MessengerLiteAndroidAccessToken)
		req.Header.Set("X-GraphQL-Client-Library", "graphservice")
	}
	req.Header.Set("X-ACS-ATTRIBUTE-IDENTIFIER", "")
	req.Header.Set("X-ACS-CONFIG-ID", token.configID)
	req.Header.Set("X-ACS-CREDENTIAL", token.credential)
	req.Header.Set("X-ACS-PROJECT-NAME", receiverFetchProjectName)
	req.Header.Set("X-ACS-TAG", token.tag)
	binaryRequest := receiverfetch.EncodeRequest(req, []byte(form.Encode()))
	encapsulated, decrypt, err := receiverfetch.Encapsulate(c.receiverFetch.keyID, c.receiverFetch.publicKey, binaryRequest)
	if err != nil {
		return nil, err
	}
	relayHeaders := http.Header{
		"Content-Type": {"message/ohttp-req"},
	}
	makeReq := c.http.MakeRequest
	if c.UseNativeTransport() {
		relayHeaders.Set("User-Agent", useragent.MessengerLiteAndroidUserAgent)
		makeReq = c.http.MakeNativeRequest
	} else {
		relayHeaders.Set("User-Agent", useragent.UserAgent)
		relayHeaders.Set("Origin", c.GetEndpoint("base_url"))
	}
	_, response, err := makeReq(ctx, "https://meta-ohttp-relay-prod.fastly-edge.com/", http.MethodPost, relayHeaders, encapsulated, types.NONE)
	if err != nil {
		return nil, err
	}
	decrypted, err := decrypt(response)
	if err != nil {
		return nil, err
	}
	status, response, err := receiverfetch.DecodeResponse(decrypted)
	if err != nil {
		return nil, err
	} else if status != http.StatusOK {
		return nil, fmt.Errorf("receiver fetch returned HTTP %d", status)
	}
	var data receiverFetchMediaResponse
	if err = parseReceiverFetchResponse(response, &data); err != nil {
		return nil, err
	}
	result := data.Media
	if result == nil || result.URL == "" {
		return nil, fmt.Errorf("receiver fetch response didn't contain media")
	}
	media = &ReceiverFetchMedia{
		URL:       result.URL,
		MimeType:  result.MimeType,
		Width:     int(receiverFetchInt(result.Width)),
		Height:    int(receiverFetchInt(result.Height)),
		expiresAt: time.UnixMilli(receiverFetchInt(result.ExpiresAt)).Add(-time.Minute),
	}
	if c.receiverFetch.media == nil {
		c.receiverFetch.media = make(map[string]*ReceiverFetchMedia)
	}
	for id, entry := range c.receiverFetch.media {
		if !time.Now().Before(entry.expiresAt) {
			delete(c.receiverFetch.media, id)
		}
	}
	c.receiverFetch.media[receiverFetchID] = media
	return media, nil
}
