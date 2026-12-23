package httpclient

import (
	"encoding/json"
	"fmt"
)

type NetworkTags struct {
	Product         string `json:"product"`
	Purpose         string `json:"purpose,omitempty"`
	RequestCategory string `json:"request_category,omitempty"`
	RetryAttempt    string `json:"retry_attempt"`
}

type RequestAnalytics struct {
	NetworkTags     NetworkTags `json:"network_tags"`
	ApplicationTags string      `json:"application_tags,omitempty"`
}

func MakeRequestAnalyticsHeader(appID string) (string, error) {
	anal := RequestAnalytics{
		NetworkTags: NetworkTags{
			Product:         appID,
			RequestCategory: "graphql",
			Purpose:         "fetch",
			RetryAttempt:    "0",
		},
	}
	hdr, err := json.Marshal(anal)
	if err != nil {
		return "", fmt.Errorf("make analytics header: %w", err)
	}
	return string(hdr), nil
}

func MakeGraphServiceAnalyticsHeader(appID string) (string, error) {
	anal := RequestAnalytics{
		NetworkTags: NetworkTags{
			Product:         appID,
			RequestCategory: "graphql",
			Purpose:         "none",
			RetryAttempt:    "0",
		},
		ApplicationTags: "graphservice",
	}
	hdr, err := json.Marshal(anal)
	if err != nil {
		return "", fmt.Errorf("make analytics header: %w", err)
	}
	return string(hdr), nil
}
