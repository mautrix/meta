//go:build ignore_tls

package mediadl

import (
	"go.mau.fi/mautrix-meta/pkg/messagix/httpclient"
)

func init() {
	httpclient.DisableTLSVerification = true
}
