package messagix

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	flatbuffers "github.com/google/flatbuffers/go"
	"github.com/rs/zerolog"

	lightspeed "go.mau.fi/mautrix-meta/pkg/instameow/flatbuffer"
	"go.mau.fi/mautrix-meta/pkg/messagix/dgw"
	"go.mau.fi/mautrix-meta/pkg/messagix/methods"
	"go.mau.fi/mautrix-meta/pkg/messagix/types"
	"go.mau.fi/mautrix-meta/pkg/messagix/useragent"
)

// EXPERIMENT (not for merge): listen-only native db 1 subscription that logs push sizes, to see
// whether the native Messenger Android protocol delivers open write content that web db 1 only bumps.
//
// Native db 1 rejects web cursors (it answers with a sentinel next cursor and never pushes), so the
// probe bootstraps a native cursor like the app's resnapshot path: web cursor -> sentinel, then
// sentinel + sync_params -> resnapshot with a native cursor, then a fresh stream with that cursor,
// which gets live pushes.

const (
	nativeProbeURL         = "https://gateway.facebook.com/lightspeed"
	nativeProbeLSVersion   = "29333564316281648"
	nativeProbeSyncParams  = "{\"bloks_version\":\"b8294ead91549c7c4c09ca35bbe02e6743aa5dc1c4a039cfac8c262df0f9f1d0\",\"full_height\":2560,\"full_width\":1600,\"gif_mime_type\":\"image/gif\",\"graphql_doc_id\":\"26090498395391582247978222509\",\"graphql_variables\":\"{\\\"enable_tpq_dff_payloads\\\":true,\\\"enable_new_message_payloads\\\":false,\\\"enable_new_group_thread_payloads\\\":false,\\\"enable_unphased_deltas\\\":false,\\\"enable_folder_thread_lists\\\":false}\",\"is_delta_message_delivery_processing_enabled\":false,\"is_total_message_visibility_enabled\":true,\"is_unified_message_query\":true,\"locale\":\"en_US\",\"mdcore_features\":{\"mdcore_variant\":\"THREAD_SETTINGS_UI\",\"only_send_subscription_callback\":false,\"resnapshot_immediately\":false,\"should_suppress_mps_handled_deltas\":true},\"mi_sot_group_feature_admin_messages_enabled\":false,\"preview_height\":960,\"preview_width\":720,\"scale\":1.75,\"snapshot_graphql_client_doc_id\":null,\"snapshot_graphql_variables\":null,\"sticker_height\":768,\"sticker_width\":480,\"xma_blob_rollout_status\":0}"
	nativeProbeStepTimeout = 30 * time.Second
)

type nativeProbeIdentity struct {
	AppID      string
	AppVersion string
	UserAgent  string
}

var (
	nativeProbeAndroid = nativeProbeIdentity{
		AppID:      useragent.MessengerLiteAndroidAppID,
		AppVersion: useragent.MessengerLiteAndroidMajorVersion + ".0.0.54.96",
		UserAgent:  useragent.MessengerLiteAndroidUserAgent,
	}
	nativeProbeIOS = nativeProbeIdentity{
		AppID:      useragent.MessengerLiteIOSAppID,
		AppVersion: "586.0.0.32.108",
		UserAgent:  useragent.MessengerLiteIOSUserAgent,
	}
)

var nativeProbeDone sync.Map

type nativeProbeQuery struct {
	Database                 string  `json:"database"`
	EpochID                  int64   `json:"epoch_id"`
	Format                   string  `json:"format"`
	LastAppliedCursor        string  `json:"last_applied_cursor"`
	NetworkEpochFailureCount string  `json:"network_epoch_failure_count"`
	SyncParams               *string `json:"sync_params,omitempty"`
	Version                  string  `json:"version"`
}

func (c *Client) startNativeProbe(ctx context.Context) {
	var identity nativeProbeIdentity
	switch c.Platform {
	case types.MessengerLiteAndroid:
		identity = nativeProbeAndroid
	case types.MessengerLiteIOS:
		identity = nativeProbeIOS
	default:
		return
	}
	if c.MessengerLite == nil {
		return
	}
	session := c.MessengerLite.GetNativeSession()
	if session == nil || session.AccessToken == "" {
		return
	}
	userID, err := strconv.ParseInt(c.socket.UserID, 10, 64)
	if err != nil || userID == 0 {
		return
	}
	if _, already := nativeProbeDone.LoadOrStore(userID, true); already {
		return
	}
	go c.runNativeProbe(ctx, session, identity, userID)
}

type nativeProbeStep struct {
	name   string
	stream *dgw.PersistentStream
	frames atomic.Int64
	first  chan []byte
	once   sync.Once
	closed chan dgw.EndOfDataReason
}

func newNativeProbeStep(name string) *nativeProbeStep {
	return &nativeProbeStep{name: name, first: make(chan []byte, 1), closed: make(chan dgw.EndOfDataReason, 1)}
}

func (c *Client) runNativeProbe(ctx context.Context, session *types.NativeSession, identity nativeProbeIdentity, userID int64) {
	log := c.Logger.With().Str("socket", "native_probe").Logger()
	ctx = log.WithContext(ctx)
	webCursor := c.syncManager.GetCursor(1)
	if webCursor == "" {
		log.Warn().Msg("Native probe: no db 1 cursor, not starting")
		return
	}
	traceID := fmt.Sprintf("%d%d%d", rand.Uint32(), rand.Uint32(), rand.Uint32())
	regionHint := c.configs.BrowserConfigTable.MessengerWebRegion.Region
	startedAt := time.Now()
	dumpDir := os.Getenv("NATIVE_PROBE_DUMP_DIR")
	var requestID atomic.Uint32
	requestID.Store(rand.Uint32N(30000))

	open := func(ctx context.Context, s *dgw.Socket, step *nativeProbeStep, cursor string, syncParams *string) error {
		payload, err := json.Marshal(&nativeProbeQuery{
			Database:                 "1",
			EpochID:                  methods.GenerateEpochID(),
			Format:                   "flatbuffer",
			LastAppliedCursor:        cursor,
			NetworkEpochFailureCount: "1",
			SyncParams:               syncParams,
			Version:                  nativeProbeLSVersion,
		})
		if err != nil {
			return err
		}
		params, err := json.Marshal(map[string]string{
			"x-dgw-streamtraceid": strconv.FormatUint(uint64(rand.Uint32()), 10) + "_" + strconv.FormatInt(time.Now().UnixMilli(), 10),
		})
		if err != nil {
			return err
		}
		step.stream, err = s.EstablishStream(ctx, dgw.StreamInit{
			Parameters:  params,
			InitPayload: marshalNativeProbeRequest(uint16(requestID.Add(1)), userID, payload),
			LogName:     "native db 1 probe " + step.name,
			FrameHandler: func(ctx context.Context, frame []byte) error {
				n := step.frames.Add(1)
				evt := log.Info().Str("step", step.name).Int64("frame", n).Int("frame_bytes", len(frame))
				resp, ok := parseNativeProbeResponse(frame)
				if ok {
					p := resp.PayloadBytes()
					evt = evt.Uint16("request_id", resp.RequestId()).Int("payload_bytes", len(p))
					if ops, err := nativeProbeOps(p); err == nil {
						evt = evt.Int("ops", len(ops)).Ints64("procs", nativeProbeProcedureIDs(ops))
					}
				}
				evt.Msg("Native probe frame")
				if dumpDir != "" {
					_ = os.WriteFile(filepath.Join(dumpDir, fmt.Sprintf("%s-%d-%03d.bin", step.name, startedAt.Unix(), n)), frame, 0o600)
				}
				if ok {
					step.once.Do(func() { step.first <- resp.PayloadBytes() })
				}
				return nil
			},
			OnClose: func(reason dgw.EndOfDataReason) {
				log.Info().Str("step", step.name).Int("reason", int(reason)).Int64("frames", step.frames.Load()).Msg("Native probe stream closed")
				select {
				case step.closed <- reason:
				default:
				}
			},
		})
		return err
	}
	waitFirst := func(ctx context.Context, step *nativeProbeStep) ([]byte, error) {
		select {
		case p := <-step.first:
			return p, nil
		case reason := <-step.closed:
			return nil, fmt.Errorf("%s stream closed before responding (reason %d)", step.name, reason)
		case <-time.After(nativeProbeStepTimeout):
			return nil, fmt.Errorf("%s stream didn't respond in time", step.name)
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}

	s := dgw.NewSocket(dgw.SocketOptions{
		Log:      log,
		Facebook: true,
		HTTPStream: &dgw.HTTPStreamOptions{
			GetClient: c.http.GetHTTPClient,
			URL:       nativeProbeURL,
			GetHeaders: func() (http.Header, error) {
				return nativeProbeHeaders(session, identity, userID, traceID, regionHint), nil
			},
		},
		OnConnect: func(ctx context.Context, s *dgw.Socket, fatalError func(error)) error {
			go func() {
				err := c.bootstrapNativeProbe(ctx, s, webCursor, open, waitFirst)
				if err != nil && ctx.Err() == nil {
					log.Warn().Err(err).Msg("Native probe bootstrap failed")
					fatalError(err)
				}
			}()
			return nil
		},
	})
	log.Info().Str("app_id", identity.AppID).Str("region_hint", regionHint).Msg("Starting native db 1 probe")
	go func() {
		<-ctx.Done()
		s.Disconnect()
	}()
	err := s.Connect(ctx)
	if ctx.Err() != nil {
		return
	}
	log.Warn().Err(err).
		Bool("unauthorized", dgw.IsUnauthorized(err)).
		Dur("lifetime", time.Since(startedAt)).
		Msg("Native probe ended, not reconnecting")
}

func (c *Client) bootstrapNativeProbe(
	ctx context.Context,
	s *dgw.Socket,
	webCursor string,
	open func(context.Context, *dgw.Socket, *nativeProbeStep, string, *string) error,
	waitFirst func(context.Context, *nativeProbeStep) ([]byte, error),
) error {
	log := zerolog.Ctx(ctx)
	sentinelStep := newNativeProbeStep("sentinel")
	if err := open(ctx, s, sentinelStep, webCursor, nil); err != nil {
		return fmt.Errorf("failed to open sentinel stream: %w", err)
	}
	p, err := waitFirst(ctx, sentinelStep)
	if err != nil {
		return err
	}
	sentinel, err := nativeProbeNextCursor(p)
	if err != nil {
		return fmt.Errorf("no next cursor in sentinel response: %w", err)
	}
	endNativeProbeStep(ctx, sentinelStep)
	syncParams := nativeProbeSyncParams
	resnapStep := newNativeProbeStep("resnapshot")
	if err = open(ctx, s, resnapStep, sentinel, &syncParams); err != nil {
		return fmt.Errorf("failed to open resnapshot stream: %w", err)
	}
	p, err = waitFirst(ctx, resnapStep)
	if err != nil {
		return err
	}
	nativeCursor, err := nativeProbeNextCursor(p)
	if err != nil {
		return fmt.Errorf("no next cursor in resnapshot: %w", err)
	} else if nativeCursor == sentinel {
		return errors.New("resnapshot returned the sentinel cursor again")
	}
	endNativeProbeStep(ctx, resnapStep)
	liveStep := newNativeProbeStep("live")
	if err = open(ctx, s, liveStep, nativeCursor, nil); err != nil {
		return fmt.Errorf("failed to open live stream: %w", err)
	}
	log.Info().Msg("Native probe live stream opened")
	return nil
}

func endNativeProbeStep(ctx context.Context, step *nativeProbeStep) {
	if step.stream == nil {
		return
	}
	if err := step.stream.EndData(ctx); err != nil && !errors.Is(err, dgw.ErrAlreadyClosed) {
		zerolog.Ctx(ctx).Debug().Err(err).Str("step", step.name).Msg("Failed to end native probe stream")
	}
}

func parseNativeProbeResponse(frame []byte) (resp *lightspeed.Response, ok bool) {
	defer func() {
		if recover() != nil {
			resp, ok = nil, false
		}
	}()
	if len(frame) < 8 {
		return nil, false
	}
	return lightspeed.GetRootAsResponse(frame, 0), true
}

func nativeProbeHeaders(session *types.NativeSession, identity nativeProbeIdentity, userID int64, traceID, regionHint string) http.Header {
	headers := http.Header{
		"Authorization":               {"OAuth " + session.AccessToken},
		"User-Agent":                  {identity.UserAgent},
		"Content-Type":                {"application/dgw-stream"},
		"X-Dgw-Authtype":              {"1:0"},
		"X-Dgw-Uuid":                  {strconv.FormatInt(userID, 10)},
		"X-Dgw-Appid":                 {identity.AppID},
		"X-Dgw-Appversion":            {identity.AppVersion},
		"X-Dgw-Deviceid":              {session.DeviceID.String()},
		"X-Dgw-Fdid":                  {session.FamilyDeviceID.String()},
		"X-Dgw-Version":               {"9"},
		"X-Dgw-Streamgrouptraceid":    {traceID},
		"X-Dgw-Loggingid":             {traceID},
		"X-Dgw-App-Stream-Group":      {"lightspeed"},
		"X-Fb-Friendly-Name":          {"StreamGroup:establishStream"},
		"X-Fb-Http-Engine":            {"Tigon/MNS/TCP"},
		"X-Fb-Request-Analytics-Tags": {`{"network_tags":{"product":"` + identity.AppID + `","purpose":"none","retry_attempt":"0"},"application_tags":"distribgw"}`},
		"X-Fb-Client-Ip":              {"True"},
		"X-Fb-Server-Cluster":         {"True"},
	}
	if regionHint != "" {
		headers.Set("X-Dgw-Regionhint", regionHint)
	}
	return headers
}

func marshalNativeProbeRequest(requestID uint16, userID int64, payload []byte) []byte {
	b := flatbuffers.NewBuilder(len(payload) + 64)
	body := b.CreateByteString(payload)
	lightspeed.RequestStart(b)
	lightspeed.RequestAddRequestId(b, requestID)
	lightspeed.RequestAddRequestType(b, 2)
	lightspeed.RequestAddPayload(b, body)
	lightspeed.RequestAddUserId(b, userID)
	lightspeed.RequestAddTransport(b, 3)
	b.Finish(lightspeed.RequestEnd(b))
	return b.FinishedBytes()
}

func logMailboxBump(ctx context.Context, echo bool) {
	zerolog.Ctx(ctx).Debug().Bool("echo", echo).Msg("Received mailbox sequence bump")
}

// Minimal Thrift compact walker for native datascript payloads:
// {1: binary, 2: list<block{1: list<op{1: byte opcode, 2: list<arg union{1: i32, 2: i64, 3: binary, 6: json}>}>}>}

type nativeProbeThrift struct {
	b []byte
	i int
}

var errNativeProbeShort = errors.New("truncated thrift payload")

func (t *nativeProbeThrift) byte() (byte, error) {
	if t.i >= len(t.b) {
		return 0, errNativeProbeShort
	}
	v := t.b[t.i]
	t.i++
	return v, nil
}

func (t *nativeProbeThrift) varint() (uint64, error) {
	var r uint64
	var s uint
	for {
		b, err := t.byte()
		if err != nil {
			return 0, err
		}
		r |= uint64(b&0x7f) << s
		if b&0x80 == 0 {
			return r, nil
		}
		s += 7
		if s > 63 {
			return 0, errors.New("varint too long")
		}
	}
}

func (t *nativeProbeThrift) zigzag() (int64, error) {
	v, err := t.varint()
	return int64(v>>1) ^ -int64(v&1), err
}

// value decodes one value; structs become map[int16]any, lists []any, binary []byte, ints int64.
func (t *nativeProbeThrift) value(typ byte, depth int) (any, error) {
	if depth > 32 {
		return nil, errors.New("thrift nesting too deep")
	}
	switch typ {
	case 1, 2:
		return typ == 1, nil
	case 3:
		b, err := t.byte()
		return int64(b), err
	case 4, 5, 6:
		return t.zigzag()
	case 7:
		t.i += 8
		if t.i > len(t.b) {
			return nil, errNativeProbeShort
		}
		return nil, nil
	case 8:
		n, err := t.varint()
		if err != nil {
			return nil, err
		}
		if uint64(len(t.b)-t.i) < n {
			return nil, errNativeProbeShort
		}
		v := t.b[t.i : t.i+int(n)]
		t.i += int(n)
		return v, nil
	case 9, 10:
		h, err := t.byte()
		if err != nil {
			return nil, err
		}
		n := uint64(h >> 4)
		if n == 15 {
			if n, err = t.varint(); err != nil {
				return nil, err
			}
		}
		if n > uint64(len(t.b)) {
			return nil, errNativeProbeShort
		}
		out := make([]any, 0, n)
		for range n {
			v, err := t.value(h&0x0f, depth+1)
			if err != nil {
				return nil, err
			}
			out = append(out, v)
		}
		return out, nil
	case 11:
		n, err := t.varint()
		if err != nil || n == 0 {
			return nil, err
		}
		kv, err := t.byte()
		if err != nil {
			return nil, err
		}
		for range n {
			if _, err = t.value(kv>>4, depth+1); err != nil {
				return nil, err
			}
			if _, err = t.value(kv&0x0f, depth+1); err != nil {
				return nil, err
			}
		}
		return nil, nil
	case 12:
		return t.structValue(depth + 1)
	default:
		return nil, fmt.Errorf("unknown thrift type %d", typ)
	}
}

func (t *nativeProbeThrift) structValue(depth int) (map[int16]any, error) {
	out := map[int16]any{}
	var last int16
	for {
		h, err := t.byte()
		if err != nil {
			return nil, err
		} else if h == 0 {
			return out, nil
		}
		fid := last + int16(h>>4)
		if h>>4 == 0 {
			v, err := t.zigzag()
			if err != nil {
				return nil, err
			}
			fid = int16(v)
		}
		last = fid
		v, err := t.value(h&0x0f, depth)
		if err != nil {
			return nil, err
		}
		out[fid] = v
	}
}

func nativeProbeOps(payload []byte) ([]map[int16]any, error) {
	t := &nativeProbeThrift{b: payload}
	root, err := t.structValue(0)
	if err != nil {
		return nil, err
	}
	blocks, _ := root[2].([]any)
	var ops []map[int16]any
	for _, blk := range blocks {
		bm, _ := blk.(map[int16]any)
		list, _ := bm[1].([]any)
		for _, op := range list {
			if om, ok := op.(map[int16]any); ok {
				ops = append(ops, om)
			}
		}
	}
	return ops, nil
}

func countNativeProbeOps(payload []byte) (int, error) {
	ops, err := nativeProbeOps(payload)
	return len(ops), err
}

// nativeProbeNextCursor returns the string argument of the op 91 [2, cursor] (next cursor register).
func nativeProbeNextCursor(payload []byte) (string, error) {
	ops, err := nativeProbeOps(payload)
	if err != nil {
		return "", err
	}
	for _, op := range ops {
		if code, _ := op[1].(int64); code != 91 {
			continue
		}
		args, _ := op[2].([]any)
		if len(args) < 2 {
			continue
		}
		reg, _ := args[0].(map[int16]any)
		val, _ := args[1].(map[int16]any)
		if idx, _ := reg[1].(int64); idx != 2 {
			continue
		}
		if cur, ok := val[3].([]byte); ok && len(cur) > 0 {
			return string(cur), nil
		}
	}
	return "", errors.New("op 91 [2, cursor] not found")
}

// nativeProbeProcedureIDs returns the distinct hashed procedure IDs called by op 86, sorted.
func nativeProbeProcedureIDs(ops []map[int16]any) []int64 {
	seen := map[int64]struct{}{}
	for _, op := range ops {
		if code, _ := op[1].(int64); code != 86 {
			continue
		}
		args, _ := op[2].([]any)
		if len(args) == 0 {
			continue
		}
		arg, _ := args[0].(map[int16]any)
		if id, ok := arg[2].(int64); ok {
			seen[id] = struct{}{}
		}
	}
	ids := make([]int64, 0, len(seen))
	for id := range seen {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	return ids
}
