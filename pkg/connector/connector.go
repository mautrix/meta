package connector

import (
	"context"
	"sync"

	"go.mau.fi/whatsmeow/store/sqlstore"
	waLog "go.mau.fi/whatsmeow/util/log"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/commands"
	"maunium.net/go/mautrix/bridgev2/status"

	"go.mau.fi/mautrix-meta/pkg/metadb"
	"go.mau.fi/mautrix-meta/pkg/msgconv"
	"go.mau.fi/mautrix-meta/pkg/msgconv/mediadl"
)

type MetaConnector struct {
	Bridge      *bridgev2.Bridge
	Config      Config
	MsgConv     *msgconv.MessageConverter
	DeviceStore *sqlstore.Container
	DB          *metadb.MetaDB

	mediaEditCache     MediaEditCache
	mediaEditCacheLock sync.RWMutex

	historyOnCreateSlots     chan struct{}
	historyOnCreateSlotsOnce sync.Once
}

var (
	_ bridgev2.NetworkConnector        = (*MetaConnector)(nil)
	_ bridgev2.MaxFileSizeingNetwork   = (*MetaConnector)(nil)
	_ bridgev2.NetworkResettingNetwork = (*MetaConnector)(nil)
	_ bridgev2.ProxyingNetwork         = (*MetaConnector)(nil)
)

func (m *MetaConnector) Init(bridge *bridgev2.Bridge) {
	initCapsOnce.Do(initCaps)
	m.Bridge = bridge
	m.DeviceStore = sqlstore.NewWithDB(
		m.Bridge.DB.RawDB,
		m.Bridge.DB.Dialect.String(),
		waLog.Zerolog(m.Bridge.Log.With().Str("db_section", "whatsmeow").Logger()),
	)
	m.Bridge.Commands.(*commands.Processor).AddHandlers(cmdToggleEncryption)
	m.DB = metadb.New(bridge.ID, bridge.DB.Database, m.Bridge.Log.With().Str("db_section", "meta").Logger())
	m.MsgConv = msgconv.New(bridge, m.DB)
	m.MsgConv.DisableViewOnce = m.Config.DisableViewOnce
	m.mediaEditCache = make(MediaEditCache)
}

func (m *MetaConnector) Start(ctx context.Context) error {
	m.ResetHTTPTransport()
	err := m.DeviceStore.Upgrade(ctx)
	if err != nil {
		return bridgev2.DBUpgradeError{Err: err, Section: "whatsmeow"}
	}
	err = m.DB.Upgrade(ctx)
	if err != nil {
		return bridgev2.DBUpgradeError{Err: err, Section: "meta"}
	}
	go m.mediaEditCacheExpireLoop(m.Bridge.BackgroundCtx)
	return nil
}

func (m *MetaConnector) SetMaxFileSize(maxSize int64) {
	m.MsgConv.MaxFileSize = maxSize
}

func (m *MetaConnector) GetName() bridgev2.BridgeName {
	return bridgev2.BridgeName{
		DisplayName:          "Facebook Messenger",
		NetworkURL:           "https://www.facebook.com/messenger",
		NetworkIcon:          "mxc://maunium.net/ygtkteZsXnGJLJHRchUwYWak",
		NetworkID:            "facebook",
		BeeperBridgeType:     "facebookgo",
		DefaultPort:          29319,
		DefaultCommandPrefix: "!fb",
	}
}

func (m *MetaConnector) SupportsProxy() {}

func (m *MetaConnector) ResetHTTPTransport() {
	cfg := m.Bridge.GetHTTPClientSettings()
	mediadl.SetHTTP(cfg)
	if m.Config.ProxyMedia && m.Bridge.Config.Proxy.URL != "" {
		mediadl.SetProxy(m.Bridge.Config.Proxy.URL)
	}
	for _, login := range m.Bridge.GetAllCachedUserLogins() {
		login.Client.(*MetaClient).Client.GetHTTP().SetConfig(cfg)
	}
}

func (m *MetaConnector) ResetNetworkConnections() {
	for _, login := range m.Bridge.GetAllCachedUserLogins() {
		client := login.Client.(*MetaClient)
		if login.BridgeState.GetPrev().StateEvent == status.StateUnknownError {
			go client.reconnectAfterNetworkReset()
		} else {
			client.Client.ForceReconnect()
			if client.waState.StateEvent == status.StateUnknownError {
				if stop := client.stopE2EEReconnect.Swap(nil); stop != nil {
					(*stop)()
				}
				go client.reconnectE2EE()
			} else {
				client.E2EEClient.ResetConnection()
			}
		}
	}
}
