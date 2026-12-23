package httpclient

import (
	"bytes"
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/google/go-querystring/query"
	"github.com/google/uuid"
	"github.com/rs/zerolog"

	"go.mau.fi/util/random"

	"go.mau.fi/mautrix-meta/pkg/messagix/bloks"
	"go.mau.fi/mautrix-meta/pkg/messagix/graphql"
	"go.mau.fi/mautrix-meta/pkg/messagix/lightspeed"
	"go.mau.fi/mautrix-meta/pkg/messagix/table"
	"go.mau.fi/mautrix-meta/pkg/messagix/types"
	"go.mau.fi/mautrix-meta/pkg/messagix/useragent"
)

// This has some overlap with makeGraphQLRequest but it's really a
// completely different API that takes a ton of different parameters
// and is used by a different client, despite also being called
// "graphql" in the url.
func (c *HTTPClient) MakeBloksRequest(ctx context.Context, doc *bloks.BloksDoc, appID string, inner bloks.BloksParamsInner, deviceID, familyDeviceID, machineID string) (*bloks.BloksBundle, error) {
	c.log.Debug().Str("bloks_app", appID).Msg("Making Bloks request")

	variables := bloks.NewBloksRequest(doc, appID, inner)

	vBytes, err := json.Marshal(variables)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal bloks variables to json string: %w", err)
	}
	c.log.Trace().Str("bloks_app", appID).Bytes("req", vBytes).Msg("Logging raw Bloks request")

	payload := &HTTPQuery{}
	payload.Method = "post"
	payload.Pretty = "false"
	payload.Format = "json"
	payload.ServerTimestamps = "true"
	payload.Locale = "en_US"
	payload.FbAPIReqFriendlyName = doc.Name + "-" + appID
	payload.ClientDocID = doc.ClientDocID
	payload.Variables = string(vBytes)

	headers := http.Header{}
	headers.Set("priority", "u=3, i")
	headers.Set("x-fb-friendly-name", doc.Name+"-"+appID)
	headers.Set("x-fb-client-ip", "True")
	headers.Set("x-fb-server-cluster", "True")

	var clientAppID string
	switch c.GetPlatform() {
	case types.MessengerLiteIOS:
		clientAppID = useragent.MessengerLiteIOSAppID
		payload.Purpose = "fetch"
		payload.EnableCanonicalNaming = "true"
		payload.EnableCanonicalVariableOverrides = "true"
		payload.EnableCanonicalNamingAmbiguousTypePrefixing = "true"
		headers.Set("user-agent", useragent.MessengerLiteIOSUserAgent)
		headers.Set("x-fb-http-engine", "Tigon/MNS/TCP")
		headers.Set("authorization", "OAuth "+useragent.MessengerLiteIOSAccessToken)
		headers.Set("x-fb-device-id", deviceID)
		headers.Set("x-fb-family-device-id", familyDeviceID)
		headers.Set("x-graphql-request-purpose", "fetch")
		headers.Set("x-root-field-name", doc.RootField)
		headers.Set("x-fb-conn-uuid-client", strings.Replace(uuid.New().String(), "-", "", -1))
		headers.Set("x-fb-rmd", "fail=Server:INVALID_MAP,Default:INVALID_MAP;v=;ip=;tkn=;reqTime=0;recvTime=0")
		headers.Set("x-graphql-client-library", "pando")

		headers.Set("x-meta-usdid-uuid", cmp.Or(c.USDID, strings.ToUpper(uuid.New().String())))

		// Skip setting encoding headers since it messes up
		// our own http library
		//
		// headers.Set("accept-encoding", "zstd")
	case types.MessengerLiteAndroid:
		clientAppID = useragent.MessengerLiteAndroidAppID
		payload.FbAPICallerClass = "graphservice"
		payload.FbAPIClientContext = `{"is_background":false}`
		payload.FbAPIAnalyticsTags = `["GraphServices"]`
		payload.ClientTraceID = uuid.New().String()
		headers.Set("user-agent", useragent.MessengerLiteAndroidUserAgent)
		headers.Set("x-fb-http-engine", "Tigon/Liger")
		headers.Set("authorization", "OAuth "+useragent.MessengerLiteAndroidAccessToken)
		headers.Set("x-fb-conn-uuid-client", base64.StdEncoding.EncodeToString(random.Bytes(16)))
		headers.Set("x-graphql-client-library", "graphservice")
		headers.Set("x-fb-connection-type", "WIFI")
		headers.Set("x-tigon-is-retry", "False")

		// https://en.wikipedia.org/wiki/Mobile_network_codes_in_ITU_region_3xx_(North_America)#U
		headers.Set("x-fb-net-hni", "310260")
		headers.Set("x-fb-sim-hni", "310240")

		if machineID != "" {
			headers.Set("x-fb-integrity-machine-id", machineID)
		}

		headers.Set("x-zero-f-device-id", familyDeviceID)
		headers.Set("x-zero-eh", "664c0faaac849cb891d0a261fbb72a12")
		headers.Set("x-zero-state", "unknown")
		headers.Set("app-scope-id-header", deviceID)

		// Skip setting encoding headers since it messes up
		// our own http library
		//
		// headers.Set("accept-encoding", "gzip, deflate")
		// headers.Set("content-encoding", "gzip")
	default:
		return nil, fmt.Errorf("platform %s does not support bloks", c.GetPlatform().String())
	}

	analyticsTags, err := MakeRequestAnalyticsHeader(clientAppID)
	if err != nil {
		return nil, err
	}
	headers.Set("x-fb-request-analytics-tags", analyticsTags)

	form, err := query.Values(payload)
	if err != nil {
		return nil, err
	}

	payloadBytes := []byte(form.Encode())

	reqUrl := c.parent.GetEndpoint("graph_graphql") // graph.facebook.com vs /api/graphql
	makeReq := c.MakeRequest
	if c.GetPlatform() == types.MessengerLiteAndroid {
		makeReq = c.MakeNativeRequest
	}
	_, respData, err := makeReq(ctx, reqUrl, "POST", headers, payloadBytes, types.FORM)

	if err != nil {
		return nil, err
	}

	c.log.Trace().Str("bloks_app", appID).Bytes("resp", respData).Msg("Logging raw Bloks response")

	var respOuter bloks.BloksResponse
	err = json.Unmarshal(respData, &respOuter)
	if err != nil {
		return nil, fmt.Errorf("parsing outer bloks payload: %w", err)
	}

	if len(respOuter.Errors) > 0 {
		errors := []string{}
		for _, e := range respOuter.Errors {
			errors = append(errors, e.Summary)
		}
		return nil, fmt.Errorf("bloks error: %s", strings.Join(errors, "; "))
	}

	innerData := ""
	if respOuter.Data.BloksApp != nil {
		innerData = respOuter.Data.BloksApp.Screen.Component.Bundle.Tree
	}
	if respOuter.Data.BloksAppFB != nil {
		innerData = respOuter.Data.BloksAppFB.RootComponent.Bundle.Tree
	}
	if respOuter.Data.BloksAction != nil {
		innerData = respOuter.Data.BloksAction.Action.Bundle.BundleAction
	}
	if respOuter.Data.BloksActionFB != nil {
		innerData = respOuter.Data.BloksActionFB.RootAction.Action.Bundle.BundleAction
	}

	if innerData == "" {
		c.log.Trace().Bytes("response", respData).Msg("failed to find inner bloks payload")
		return nil, fmt.Errorf("couldn't find inner bloks payload")
	}

	var respInner bloks.BloksBundle
	err = json.Unmarshal([]byte(innerData), &respInner)
	if err != nil {
		c.log.Trace().Bytes("response", respData).Msg("failed to parse inner bloks payload")
		return nil, fmt.Errorf("parsing inner bloks payload: %w", err)
	}

	if c.LogRedactedLoginResponses {
		if err = bloks.LogRedactedBundle(c.log, appID, []byte(innerData)); err != nil {
			return nil, err
		}
	}

	return &respInner, nil
}

var AntiJSPrefix = []byte("for (;;);")

type messengerNativeSessionClient interface {
	GetMessengerNativeSession() *types.NativeSession
}

func ParseNativeGraphError(status int, body []byte) error {
	var resp struct {
		Error struct {
			Code      int    `json:"code"`
			Subcode   int    `json:"error_subcode"`
			Message   string `json:"message"`
			ErrorData struct {
				URL string `json:"url"`
			} `json:"error_data"`
		} `json:"error"`
	}
	if len(body) > 0 && json.Unmarshal(body, &resp) == nil && resp.Error.Code != 0 {
		switch resp.Error.Code {
		case 190:
			if resp.Error.Subcode == 459 || resp.Error.Subcode == 490 {
				return RedirectedError{Type: ErrCheckpointRequired, URL: resp.Error.ErrorData.URL}
			}
			return fmt.Errorf("%w: %s", ErrTokenInvalidated, resp.Error.Message)
		case 4, 17, 32, 613:
			return fmt.Errorf("%w: %s", ErrRateLimited, resp.Error.Message)
		}
	}
	if status == http.StatusTooManyRequests {
		return ErrRateLimited
	}
	return nil
}

func (c *HTTPClient) makeNativeGraphQLRequest(ctx context.Context, name string, graphQLDoc graphql.GraphQLDoc, vBytes []byte, session *types.NativeSession) (*http.Response, []byte, error) {
	payload := &HTTPQuery{
		Method:               "post",
		Pretty:               "false",
		Format:               "json",
		ServerTimestamps:     "true",
		Locale:               "en_US",
		FbAPICallerClass:     cmp.Or(graphQLDoc.CallerClass, "graphservice"),
		FbAPIClientContext:   `{"is_background":false}`,
		FbAPIAnalyticsTags:   `["GraphServices"]`,
		FbAPIReqFriendlyName: graphQLDoc.FriendlyName,
		ClientTraceID:        uuid.NewString(),
		Variables:            string(vBytes),
		DocID:                graphQLDoc.DocID,
	}
	if graphQLDoc.ClientDocID != "" {
		payload.ClientDocID = graphQLDoc.ClientDocID
		payload.DocID = ""
	}
	form, err := query.Values(payload)
	if err != nil {
		return nil, nil, err
	}
	payloadBytes := []byte(form.Encode())

	headers := http.Header{}
	headers.Set("authorization", "OAuth "+session.AccessToken)
	headers.Set("priority", "u=3, i")
	headers.Set("user-agent", useragent.MessengerLiteAndroidUserAgent)
	headers.Set("x-fb-friendly-name", graphQLDoc.FriendlyName)
	headers.Set("x-fb-http-engine", "Tigon/Liger")
	headers.Set("x-graphql-client-library", "graphservice")
	headers.Set("x-fb-client-ip", "True")
	headers.Set("x-fb-server-cluster", "True")
	headers.Set("x-fb-connection-type", "WIFI")
	headers.Set("x-tigon-is-retry", "False")
	if analyticsTags, err := MakeGraphServiceAnalyticsHeader(cmp.Or(session.AppID, useragent.MessengerLiteAndroidAppID)); err == nil {
		headers.Set("x-fb-request-analytics-tags", analyticsTags)
	}
	if session.DeviceID != uuid.Nil {
		headers.Set("app-scope-id-header", session.DeviceID.String())
	}
	if session.FamilyDeviceID != uuid.Nil {
		headers.Set("x-zero-f-device-id", session.FamilyDeviceID.String())
	}
	if session.MachineID != "" {
		headers.Set("x-fb-integrity-machine-id", session.MachineID)
	}

	reqURL := c.parent.GetEndpoint("native_graphql")
	var resp *http.Response
	var respData []byte
	if graphQLDoc.NoRetry {
		resp, respData, err = c.MakeNativeRequestOnce(ctx, reqURL, "POST", headers, payloadBytes, types.FORM)
	} else {
		resp, respData, err = c.makeRequest(ctx, c.GetNativeHTTPClient, reqURL, "POST", headers, payloadBytes, types.FORM, func(e *zerolog.Event) *zerolog.Event {
			return e.Str("graphql_method", name)
		})
	}
	respData = bytes.TrimPrefix(respData, AntiJSPrefix)
	if resp != nil {
		if graphErr := ParseNativeGraphError(resp.StatusCode, respData); graphErr != nil {
			return resp, respData, graphErr
		}
	}
	return resp, respData, err
}

func (c *HTTPClient) MakeGraphQLRequest(ctx context.Context, name string, variables interface{}) (*http.Response, []byte, error) {
	graphQLDoc, ok := graphql.GraphQLDocs[name]
	if !ok {
		return nil, nil, fmt.Errorf("could not find graphql doc by the name of: %s", name)
	}

	vBytes, err := json.Marshal(variables)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to marshal graphql variables to json string: %w", err)
	}

	if native, ok := c.parent.(messengerNativeSessionClient); ok {
		if session := native.GetMessengerNativeSession(); session != nil && session.AccessToken != "" {
			return c.makeNativeGraphQLRequest(ctx, name, graphQLDoc, vBytes, session)
		}
	}

	payload := c.NewHTTPQuery()
	payload.FbAPICallerClass = graphQLDoc.CallerClass
	if payload.FbAPICallerClass == "" {
		payload.FbAPICallerClass = "RelayModern"
	}
	payload.FbAPIReqFriendlyName = graphQLDoc.FriendlyName
	payload.Variables = string(vBytes)
	payload.ServerTimestamps = "true"
	payload.DocID = graphQLDoc.DocID
	if graphQLDoc.ClientDocID != "" {
		payload.ClientDocID = graphQLDoc.ClientDocID
		payload.DocID = ""
	}
	payload.Jssesw = graphQLDoc.Jsessw

	form, err := query.Values(payload)
	if err != nil {
		return nil, nil, err
	}

	payloadBytes := []byte(form.Encode())

	headers := c.BuildHeaders(true, false)
	headers.Set("x-fb-friendly-name", graphQLDoc.FriendlyName)
	headers.Set("sec-fetch-dest", "empty")
	headers.Set("sec-fetch-mode", "cors")
	headers.Set("sec-fetch-site", "same-origin")
	headers.Set("origin", c.parent.GetEndpoint("base_url"))
	headers.Set("referer", c.parent.GetEndpoint("messages")+"/")

	reqUrl := c.parent.GetEndpoint(cmp.Or(graphQLDoc.EndpointName, "graphql"))
	//c.Logger.Info().Any("url", reqUrl).Any("payload", string(payloadBytes)).Any("headers", headers).Msg("Sending graphQL request.")
	var resp *http.Response
	var respData []byte
	if graphQLDoc.NoRetry {
		resp, respData, err = c.MakeRequestOnce(ctx, reqUrl, "POST", headers, payloadBytes, types.FORM)
	} else {
		getClient := c.GetHTTPClient
		if graphQLDoc.SlowQuery {
			getClient = c.lsSyncClient
		}
		resp, respData, err = c.makeRequest(ctx, getClient, reqUrl, "POST", headers, payloadBytes, types.FORM, func(e *zerolog.Event) *zerolog.Event {
			return e.Str("graphql_method", name)
		})
	}
	if err == nil && resp != nil {
		c.updateCookies(ctx, resp)
	}
	respData = bytes.TrimPrefix(respData, AntiJSPrefix)
	return resp, respData, err
}

func wrapLSGraphQLError(resp *types.ErrorResponse, err error) error {
	if resp.IsRateLimited() {
		return fmt.Errorf("%w: %w", ErrRateLimited, err)
	}
	return err
}

func (c *HTTPClient) MakeLSRequest(ctx context.Context, variables *graphql.LSPlatformGraphQLLightspeedVariables, reqType int) (*table.LSTable, error) {
	strPayload, err := json.Marshal(&variables)
	if err != nil {
		return nil, err
	}

	lsVariables := &graphql.LSPlatformGraphQLLightspeedRequestPayload{
		DeviceID:              c.configs.BrowserConfigTable.MqttWebDeviceID.ClientID,
		IncludeChatVisibility: false,
		RequestID:             c.lsRequests,
		RequestPayload:        string(strPayload),
		RequestType:           reqType,
	}
	c.lsRequests++

	var lsRequestQueryName string
	if c.parent.GetPlatform().IsMessenger() {
		lsRequestQueryName = "LSPlatformGraphQLLightspeedRequestQuery"
	} else {
		lsRequestQueryName = "LSPlatformGraphQLLightspeedRequestForIGDQuery"
	}
	_, respBody, err := c.MakeGraphQLRequest(ctx, lsRequestQueryName, &lsVariables)
	if err != nil {
		return nil, err
	}

	var graphQLData *graphql.LSPlatformGraphQLLightspeedRequestQuery
	err = json.Unmarshal(respBody, &graphQLData)
	if err != nil {
		if len(respBody) < 4096 {
			c.log.Debug().Str("respBody", base64.StdEncoding.EncodeToString(respBody)).Msg("Errored LS response bytes")
		} else {
			c.log.Debug().Str("respBody", base64.StdEncoding.EncodeToString(respBody[:4096])).Msg("Errored LS response bytes (truncated)")
		}
		return nil, fmt.Errorf("failed to unmarshal LSRequest response bytes into LSPlatformGraphQLLightspeedRequestQuery struct: %w", err)
	}
	if graphQLData.ErrorCode != 0 {
		c.log.Warn().
			Str("error_description", graphQLData.ErrorDescription).
			Str("error_summary", graphQLData.ErrorSummary).
			Int("error_code", graphQLData.ErrorCode).
			Msg("GraphQL error in lightspeed request")
		if graphQLData.Data == nil {
			return nil, wrapLSGraphQLError(&graphQLData.ErrorResponse, fmt.Errorf("graphql error %w", &graphQLData.ErrorResponse))
		}
	} else if graphQLData.Data == nil {
		if err = graphQLData.WrapGQLErrors(); err != nil {
			return nil, wrapLSGraphQLError(&graphQLData.ErrorResponse, err)
		}
		c.log.Debug().RawJSON("respBody", respBody).Msg("LS response with no data and no error")
		return nil, fmt.Errorf("graphql request didn't return data")
	}
	var lightSpeedRes []byte
	var deps lightspeed.DependencyList
	if graphQLData.Data.LightspeedWebRequestForIG != nil {
		lightSpeedRes = []byte(graphQLData.Data.LightspeedWebRequestForIG.Payload)
		deps = graphQLData.Data.LightspeedWebRequestForIG.Dependencies
	} else if graphQLData.Data.Viewer.LightspeedWebRequest != nil {
		lightSpeedRes = []byte(graphQLData.Data.Viewer.LightspeedWebRequest.Payload)
		deps = graphQLData.Data.Viewer.LightspeedWebRequest.Dependencies
	}
	if len(lightSpeedRes) == 0 {
		if err = graphQLData.AsError(); err != nil {
			if graphQLData.ErrorCode != 0 {
				err = fmt.Errorf("graphql error %w", err)
			}
			return nil, wrapLSGraphQLError(&graphQLData.ErrorResponse, err)
		}
		c.log.Debug().RawJSON("respBody", respBody).Msg("LS response with no lightspeed response data and no error")
		return nil, fmt.Errorf("graphql request didn't return LS data")
	}
	var lsData *lightspeed.LightSpeedData
	err = json.Unmarshal(lightSpeedRes, &lsData)
	if err != nil {
		c.log.Debug().RawJSON("respBody", respBody).Msg("Response data for errored inner response")
		return nil, fmt.Errorf("failed to unmarshal LSRequest lightspeed payload into lightspeed.LightSpeedData: %w", err)
	}

	lsTable := &table.LSTable{}
	lsDecoder := lightspeed.NewLightSpeedDecoder(deps.ToMap(), lsTable)
	lsDecoder.Decode(lsData.Steps)

	return lsTable, nil
}
