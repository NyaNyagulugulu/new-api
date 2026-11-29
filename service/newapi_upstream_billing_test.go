package service

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/model"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestFetchNewAPIUpstreamBillingLogs(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/api/log/token", r.URL.Path)
		assert.Equal(t, "0", r.URL.Query().Get("p"))
		assert.Equal(t, "1000", r.URL.Query().Get("page_size"))
		assert.Equal(t, "Bearer sk-upstream", r.Header.Get("Authorization"))
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"success": true,
			"data": {
				"items": [
					{"request_id": "request-ok", "type": 2, "quota": 200000},
					{"request_id": "request-error", "type": 5, "quota": 900000},
					{"request_id": "", "type": 2, "quota": 800000},
					{"request_id": "request-negative", "type": 2, "quota": -1}
				]
			}
		}`))
	}))
	t.Cleanup(server.Close)
	baseURL := server.URL
	channel := &model.Channel{BaseURL: &baseURL}

	entries, retryAfter, err := fetchNewAPIUpstreamBillingLogs(
		context.Background(),
		channel,
		"sk-upstream",
		500000,
	)

	require.NoError(t, err)
	assert.Zero(t, retryAfter)
	require.Len(t, entries, 1)
	assert.Equal(t, "request-ok", entries[0].RequestID)
	assert.Equal(t, int64(200000), entries[0].Quota)
	assert.InDelta(t, 0.4, entries[0].CostUSD, 1e-12)
	assert.Equal(t, float64(500000), entries[0].QuotaPerUnit)
}

func TestDecodeNewAPIUpstreamBillingLogsAcceptsArrayAndPage(t *testing.T) {
	for name, body := range map[string]string{
		"array": `[{"request_id":"array","type":2,"quota":1}]`,
		"page":  `{"items":[{"request_id":"page","type":2,"quota":2}],"total":1}`,
	} {
		t.Run(name, func(t *testing.T) {
			entries, err := decodeNewAPIUpstreamBillingLogs(json.RawMessage(body))
			require.NoError(t, err)
			require.Len(t, entries, 1)
			assert.Equal(t, name, entries[0].RequestID)
		})
	}
}

func TestNextNewAPIUpstreamBillingChannelRotatesPerHost(t *testing.T) {
	newAPIUpstreamBillingState.Lock()
	delete(newAPIUpstreamBillingState.lastChannel, "https://example.test")
	newAPIUpstreamBillingState.Unlock()

	assert.Equal(t, 2, nextNewAPIUpstreamBillingChannel("https://example.test", []int{2, 5, 9}))
	assert.Equal(t, 5, nextNewAPIUpstreamBillingChannel("https://example.test", []int{2, 5, 9}))
	assert.Equal(t, 9, nextNewAPIUpstreamBillingChannel("https://example.test", []int{2, 5, 9}))
	assert.Equal(t, 2, nextNewAPIUpstreamBillingChannel("https://example.test", []int{2, 5, 9}))
	assert.Equal(
		t,
		7,
		nextNewAPIUpstreamBillingChannel("https://other.example.test", []int{7}),
	)
}
