package connector

import (
	"testing"
	"time"
)

func TestMaxCachedStateAgeFollowsRefreshInterval(t *testing.T) {
	tests := []struct {
		refreshSeconds int
		want           time.Duration
	}{
		{refreshSeconds: 43200, want: 12 * time.Hour},
		{refreshSeconds: 72000, want: 20 * time.Hour},
		{refreshSeconds: 0, want: 24 * time.Hour},
		{refreshSeconds: 7 * 24 * 3600, want: 24 * time.Hour},
	}
	for _, tc := range tests {
		m := &MetaClient{Main: &MetaConnector{Config: Config{ForceRefreshIntervalSeconds: tc.refreshSeconds}}}
		if got := m.maxCachedStateAge(); got != tc.want {
			t.Errorf("refresh %ds: got %s, want %s", tc.refreshSeconds, got, tc.want)
		}
	}
}
