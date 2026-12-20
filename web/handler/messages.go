package handler

import (
	"bytes"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"time"

	"tp-agt-web/converter"
)

// MessagesHandler holds dependencies for the /v1/messages endpoint.
type MessagesHandler struct {
	LLMAPIURI string
	LLMAPIKey string
	ModelName string
	Client    *http.Client
}

// NewMessagesHandler creates a MessagesHandler with a default HTTP client.
// The client is configured to skip TLS verification and bypass system proxy,
// matching the Python adapter's verify=False and proxies={} behavior for
// internal/corporate upstream servers.
//
// timeoutMS 是上游单请求超时（毫秒），取自 cfg.yml 的 llm.timeout_ms，
// 需要与 claude 引擎侧的 API_TIMEOUT_MS 保持一致，避免转换层过早断连。
func NewMessagesHandler(uri, key, model string, timeoutMS int) *MessagesHandler {
	if timeoutMS <= 0 {
		timeoutMS = 300_000
	}
	return &MessagesHandler{
		LLMAPIURI: uri,
		LLMAPIKey: key,
		ModelName: model,
		Client: &http.Client{
			Timeout: time.Duration(timeoutMS) * time.Millisecond,
			Transport: &http.Transport{
				TLSClientConfig: &tls.Config{
					InsecureSkipVerify: true,
				},
				Proxy: nil, // explicitly bypass system proxy
			},
		},
	}
}

// ServeHTTP handles POST /v1/messages — the main message creation endpoint.
func (h *MessagesHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	startTime := time.Now()

	if r.Method != http.MethodPost {
		WriteError(w, http.StatusMethodNotAllowed, "invalid_request_error", "method not allowed")
		return
	}

	// Read body
	body, err := io.ReadAll(r.Body)
	if err != nil {
		WriteError(w, http.StatusBadRequest, "invalid_request_error", "failed to read request body")
		return
	}
	defer r.Body.Close()

	var data map[string]interface{}
	if err := json.Unmarshal(body, &data); err != nil {
		WriteError(w, http.StatusBadRequest, "invalid_request_error", "invalid JSON in request body")
		return
	}

	slog.Debug(fmt.Sprintf("Request body: %s", truncateStr(string(body), 500)))

	// Validate messages
	messages, ok := data["messages"].([]interface{})
	if !ok || len(messages) == 0 {
		WriteError(w, http.StatusBadRequest, "invalid_request_error", "messages must be a non-empty list")
		return
	}

	stream, _ := data["stream"].(bool)
	// 用请求里的 model 字段作为上游模型名，缺省回退到配置的默认模型。
	// 这样 claude 引擎按 tier（opus/sonnet/haiku/subagent）发来的不同 model 能被正确透传。
	anthropicModel := converter.AnthropicModel(data, h.ModelName)
	// 引擎传来的模型名可能带 "[1m]" 上下文后缀，上游 OpenAI API 只认纯模型名，需去掉。
	upstreamModel := converter.StripContextSuffix(anthropicModel)

	// Convert request
	openaiReq, err := converter.AnthropicToOpenAIRequest(data, upstreamModel)
	if err != nil {
		slog.Error(fmt.Sprintf("Failed to convert request: %v", err))
		WriteError(w, http.StatusInternalServerError, "internal_error", "failed to convert request")
		return
	}

	upstreamURL := fmt.Sprintf("%s/chat/completions", h.LLMAPIURI)
	slog.Info(fmt.Sprintf("forward to %s, model=%s, stream=%v", upstreamURL, upstreamModel, stream))

	reqBody, _ := json.Marshal(openaiReq)

	if stream {
		h.handleStream(w, r, upstreamURL, reqBody, anthropicModel, startTime)
	} else {
		h.handleNonStream(w, r, upstreamURL, reqBody, anthropicModel, startTime)
	}
}

func (h *MessagesHandler) handleStream(w http.ResponseWriter, r *http.Request, upstreamURL string, reqBody []byte, anthropicModel string, startTime time.Time) {
	// bytes.NewReader implements io.Reader and is recognized by net/http which
	// auto-sets Content-Length; avoids chunked transfer encoding.
	upstreamReq, err := http.NewRequestWithContext(r.Context(), http.MethodPost, upstreamURL, bytes.NewReader(reqBody))
	if err != nil {
		WriteError(w, http.StatusInternalServerError, "internal_error", "failed to create upstream request")
		return
	}
	upstreamReq.Header.Set("Content-Type", "application/json")
	upstreamReq.Header.Set("Authorization", "Bearer "+h.LLMAPIKey)

	resp, err := h.Client.Do(upstreamReq)
	if err != nil {
		slog.Error(fmt.Sprintf("Upstream request failed: %v", err))
		WriteError(w, http.StatusBadGateway, "api_error", fmt.Sprintf("Upstream API error: %v", err))
		return
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		slog.Error(fmt.Sprintf("Upstream error: %d - %s", resp.StatusCode, string(body)))
		WriteError(w, http.StatusBadGateway, "api_error", fmt.Sprintf("Upstream API returned %d", resp.StatusCode))
		return
	}

	// Set SSE headers
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Request-Id", converter.GenerateMsgID())
	w.WriteHeader(http.StatusOK)

	if err := converter.GenerateAnthropicSSE(resp.Body, w, anthropicModel); err != nil {
		slog.Error(fmt.Sprintf("SSE conversion error: %v", err))
	}

	elapsed := time.Since(startTime)
	slog.Info(fmt.Sprintf("Stream request processed in %.2fs", elapsed.Seconds()))
}

func (h *MessagesHandler) handleNonStream(w http.ResponseWriter, r *http.Request, upstreamURL string, reqBody []byte, anthropicModel string, startTime time.Time) {
	// bytes.NewReader implements io.Reader and is recognized by net/http which
	// auto-sets Content-Length; avoids chunked transfer encoding.
	upstreamReq, err := http.NewRequestWithContext(r.Context(), http.MethodPost, upstreamURL, bytes.NewReader(reqBody))
	if err != nil {
		WriteError(w, http.StatusInternalServerError, "internal_error", "failed to create upstream request")
		return
	}
	upstreamReq.Header.Set("Content-Type", "application/json")
	upstreamReq.Header.Set("Authorization", "Bearer "+h.LLMAPIKey)

	resp, err := h.Client.Do(upstreamReq)
	if err != nil {
		slog.Error(fmt.Sprintf("Upstream request failed: %v", err))
		WriteError(w, http.StatusBadGateway, "api_error", fmt.Sprintf("Upstream API error: %v", err))
		return
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(resp.Body)

	if resp.StatusCode != http.StatusOK {
		slog.Error(fmt.Sprintf("Upstream error: %d - %s", resp.StatusCode, string(body)))
		WriteError(w, http.StatusBadGateway, "api_error", fmt.Sprintf("Upstream API returned %d", resp.StatusCode))
		return
	}

	var openaiResp map[string]interface{}
	if err := json.Unmarshal(body, &openaiResp); err != nil {
		slog.Error(fmt.Sprintf("Failed to parse upstream response: %v", err))
		WriteError(w, http.StatusInternalServerError, "internal_error", "failed to parse upstream response")
		return
	}

	anthropicResp := converter.OpenAIToAnthropicResponse(openaiResp, anthropicModel)
	msgID, _ := anthropicResp["id"].(string)
	w.Header().Set("X-Request-Id", msgID)
	WriteJSON(w, http.StatusOK, anthropicResp)

	elapsed := time.Since(startTime)
	slog.Info(fmt.Sprintf("Non-stream request processed in %.2fs", elapsed.Seconds()))
}

// ---------------------------------------------------------------------------
// Helpers
// ---------------------------------------------------------------------------

func truncateStr(s string, maxLen int) string {
	runes := []rune(s)
	if len(runes) > maxLen {
		return string(runes[:maxLen]) + "..."
	}
	return s
}
