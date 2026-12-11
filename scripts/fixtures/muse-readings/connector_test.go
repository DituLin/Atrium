package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestConnectorOnlyAllowsAuthenticatedSyntheticRead(t *testing.T) {
	const host = "127.0.0.1:18001"
	const token = "fixture-test-only-bearer"
	const requestID = "fresh-core-request"
	const read = `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"get_synthetic_aquarium_temperature","arguments":{}}}`
	const list = `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`
	calls := 0
	handler := newConnectorHandler(host, token, func(context.Context) (connectorReading, error) {
		calls++
		return connectorReading{Synthetic: true, CoreRequestID: requestID}, nil
	})
	request := func(method, path, requestHost, key, body string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, "http://"+requestHost+path, strings.NewReader(body))
		if key != "" {
			req.Header.Set("Authorization", "Bearer "+key)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, req)
		return res
	}
	if res := request("POST", "/mcp", host, "", read); res.Code != http.StatusUnauthorized || res.Header().Get("WWW-Authenticate") != "Bearer" {
		t.Fatalf("missing key did not produce bearer challenge, status %d", res.Code)
	}
	if status := request("POST", "/mcp", host, "incorrect", read).Code; status != 401 {
		t.Fatalf("wrong key: %d", status)
	}
	if status := request("POST", "/mcp", "invalid.test", token, read).Code; status != 403 {
		t.Fatalf("untrusted host: %d", status)
	}
	if status := request("POST", "/api/v1/integrations", host, token, read).Code; status != 404 {
		t.Fatalf("unexpected Core route: %d", status)
	}
	if status := request("PUT", "/mcp", host, token, read).Code; status != 405 {
		t.Fatalf("unexpected method: %d", status)
	}
	if status := request("POST", "/mcp", host, token, strings.Repeat(" ", 40<<10)+read).Code; status != 413 {
		t.Fatalf("oversized payload: %d", status)
	}
	res := request("POST", "/mcp", host, token, list)
	var response struct {
		Result struct {
			Tools []struct {
				Name string `json:"name"`
			} `json:"tools"`
		} `json:"result"`
	}
	if err := json.Unmarshal(res.Body.Bytes(), &response); err != nil || len(response.Result.Tools) != 1 || response.Result.Tools[0].Name != "get_synthetic_aquarium_temperature" || calls != 0 {
		t.Fatalf("tool discovery was not isolated: %s", res.Body.String())
	}
	res = request("POST", "/mcp", host, token, strings.Replace(read, `"arguments":{}`, `"arguments":{"id":"other"}`, 1))
	if calls != 0 {
		t.Fatalf("unexpected argument reached the synthetic read: %s", res.Body.String())
	}
	res = request("POST", "/mcp", host, token, read)
	if res.Code != 200 || !strings.Contains(res.Body.String(), requestID) || calls != 1 {
		t.Fatalf("authorized read did not return the upstream Core receipt: %d %s", res.Code, res.Body.String())
	}
}
