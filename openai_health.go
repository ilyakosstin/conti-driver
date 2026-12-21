package main

import (
	"context"
	"net/http"
	"sync/atomic"
	"time"
)

type openAIStatus struct {
	State      string `json:"state"`
	HTTPStatus int    `json:"httpStatus,omitempty"`
}

type openAIMonitor struct {
	latest atomic.Pointer[openAIStatus]
}

func (m *openAIMonitor) status() openAIStatus {
	if result := m.latest.Load(); result != nil {
		return *result
	}
	return openAIStatus{State: "waiting"}
}

func (m *openAIMonitor) run(ctx context.Context) {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: 5 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "https://api.openai.com/v1/models", nil)
		result := openAIStatus{State: "network_error"}
		if res, err := client.Do(req); err == nil {
			res.Body.Close()
			result = openAIStatus{State: "api_error", HTTPStatus: res.StatusCode}
			if res.StatusCode == http.StatusUnauthorized {
				result.State = "reachable"
			}
		}
		m.latest.Store(&result)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
