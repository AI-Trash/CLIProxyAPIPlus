package executor

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/MoeForge/moego/ojson"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/runtime/executor/helps"
	cliproxyauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
	cliproxyexecutor "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/executor"
	sdktranslator "github.com/router-for-me/CLIProxyAPI/v8/sdk/translator"
)

func TestCommandCodeExecutor_ExecuteStream_CodexResponseFormat(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.Write([]byte(`{"type":"text-delta","text":"Hello"}` + "\n"))
		w.Write([]byte(`{"type":"text-delta","text":" world"}` + "\n"))
		w.Write([]byte(`{"type":"finish","totalUsage":{"inputTokens":10,"outputTokens":5,"totalTokens":15,"inputTokenDetails":{"cacheReadTokens":4}}}` + "\n"))
	}))
	defer upstream.Close()

	exec := NewCommandCodeExecutor(&config.Config{})
	auth := &cliproxyauth.Auth{
		ID:         "test-auth",
		Provider:   "commandcode",
		Metadata:   map[string]any{"api_key": "test-key", "base_url": upstream.URL},
		Attributes: map[string]string{"base_url": upstream.URL},
	}

	req := cliproxyexecutor.Request{
		Model:   "deepseek/deepseek-v4-pro",
		Payload: []byte(`{"model":"deepseek-v4-pro","input":"hi","stream":true}`),
	}
	opts := cliproxyexecutor.Options{
		Stream:          true,
		SourceFormat:    sdktranslator.FromString("openai-response"),
		OriginalRequest: req.Payload,
	}

	result, err := exec.ExecuteStream(context.Background(), auth, req, opts)
	if err != nil {
		t.Fatalf("ExecuteStream failed: %v", err)
	}
	if result == nil {
		t.Fatal("result is nil")
	}

	var chunks []string
	for ch := range result.Chunks {
		if ch.Err != nil {
			t.Fatalf("stream error: %v", ch.Err)
		}
		if ch.Payload != nil {
			chunks = append(chunks, string(ch.Payload))
		}
	}

	joined := strings.Join(chunks, "\n")
	t.Logf("Chunks: %s", joined)

	if !strings.Contains(joined, `"type":"response.output_item.done"`) {
		t.Errorf("missing response.output_item.done\nGot:\n%s", joined)
	}
	if !strings.Contains(joined, `"type":"response.completed"`) {
		t.Errorf("missing response.completed\nGot:\n%s", joined)
	}
	if !strings.Contains(joined, `"input_tokens":10`) {
		t.Errorf("missing responses usage\nGot:\n%s", joined)
	}
	if !strings.Contains(joined, `"output_tokens":5`) {
		t.Errorf("missing responses output usage\nGot:\n%s", joined)
	}
	if !strings.Contains(joined, `"cached_tokens":4`) {
		t.Errorf("missing cached tokens\nGot:\n%s", joined)
	}
}

func TestCommandCodeExecutor_ExecuteStream_OpenAIFormatReasoning(t *testing.T) {
	// command-code@1.96.1 stream events: reasoning-start/delta/end + text-delta + finish
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.Write([]byte(`{"type":"reasoning-start"}` + "\n"))
		w.Write([]byte(`{"type":"reasoning-delta","text":"thinking..."}` + "\n"))
		w.Write([]byte(`{"type":"reasoning-end"}` + "\n"))
		w.Write([]byte(`{"type":"text-delta","text":"done"}` + "\n"))
		w.Write([]byte(`{"type":"finish","totalUsage":{"inputTokens":8,"outputTokens":3,"inputTokenDetails":{"cacheReadTokens":5,"cacheWriteTokens":2}},"finishReason":"end_turn"}` + "\n"))
	}))
	defer upstream.Close()

	exec := NewCommandCodeExecutor(&config.Config{})
	auth := &cliproxyauth.Auth{
		ID:         "test-auth",
		Provider:   "commandcode",
		Metadata:   map[string]any{"api_key": "test-key", "base_url": upstream.URL},
		Attributes: map[string]string{"base_url": upstream.URL},
	}

	req := cliproxyexecutor.Request{
		Model:   "deepseek/deepseek-v4-pro",
		Payload: []byte(`{"model":"deepseek-v4-pro","messages":[{"role":"user","content":"hi"}],"stream":true}`),
	}
	opts := cliproxyexecutor.Options{
		Stream:          true,
		SourceFormat:    sdktranslator.FromString("openai"),
		OriginalRequest: req.Payload,
	}

	result, err := exec.ExecuteStream(context.Background(), auth, req, opts)
	if err != nil {
		t.Fatalf("ExecuteStream failed: %v", err)
	}

	var chunks []string
	for ch := range result.Chunks {
		if ch.Err != nil {
			t.Fatalf("stream error: %v", ch.Err)
		}
		if ch.Payload != nil {
			chunks = append(chunks, string(ch.Payload))
		}
	}

	joined := strings.Join(chunks, "\n")
	if !strings.Contains(joined, `"reasoning_content":"thinking..."`) {
		t.Errorf("missing reasoning_content delta\nGot:\n%s", joined)
	}
	if !strings.Contains(joined, `"delta":{"content":"done"}`) {
		t.Errorf("missing content delta\nGot:\n%s", joined)
	}
}

func TestCommandCodeExecutor_ExecuteStream_OpenAIFormat(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.Write([]byte(`{"type":"text-delta","text":"Hello"}` + "\n"))
		w.Write([]byte(`{"type":"finish","totalUsage":{"inputTokens":10,"outputTokens":5,"inputTokenDetails":{"cacheReadTokens":6}}}` + "\n"))
	}))
	defer upstream.Close()

	exec := NewCommandCodeExecutor(&config.Config{})
	auth := &cliproxyauth.Auth{
		ID:         "test-auth",
		Provider:   "commandcode",
		Metadata:   map[string]any{"api_key": "test-key", "base_url": upstream.URL},
		Attributes: map[string]string{"base_url": upstream.URL},
	}

	req := cliproxyexecutor.Request{
		Model:   "deepseek/deepseek-v4-pro",
		Payload: []byte(`{"model":"deepseek-v4-pro","messages":[{"role":"user","content":"hi"}],"stream":true}`),
	}
	opts := cliproxyexecutor.Options{
		Stream:          true,
		SourceFormat:    sdktranslator.FromString("openai"),
		OriginalRequest: req.Payload,
	}

	result, err := exec.ExecuteStream(context.Background(), auth, req, opts)
	if err != nil {
		t.Fatalf("ExecuteStream failed: %v", err)
	}

	var chunks []string
	for ch := range result.Chunks {
		if ch.Err != nil {
			t.Fatalf("stream error: %v", ch.Err)
		}
		if ch.Payload != nil {
			chunks = append(chunks, string(ch.Payload))
		}
	}

	joined := strings.Join(chunks, "\n")

	if !strings.Contains(joined, `"delta":{"content":"Hello"}`) {
		t.Errorf("missing content delta\nGot:\n%s", joined)
	}
	if !strings.Contains(joined, `"finish_reason":"stop"`) {
		t.Errorf("missing finish_reason\nGot:\n%s", joined)
	}
	if !strings.Contains(joined, `"prompt_tokens":10`) {
		t.Errorf("missing usage\nGot:\n%s", joined)
	}
	if !strings.Contains(joined, `"prompt_tokens_details":{"cached_tokens":6}`) {
		t.Errorf("missing cached token usage\nGot:\n%s", joined)
	}
}

func TestCommandCodeExecutor_ExecuteStream_OpenAIFormatToolCall(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.Write([]byte(`{"type":"text-delta","text":"Let me look at the project structure."}` + "\n"))
		w.Write([]byte(`{"type":"tool-call","toolCallId":"call_list","toolName":"list_files","input":{"path":"."}}` + "\n"))
		w.Write([]byte(`{"type":"finish","finishReason":"tool-calls","totalUsage":{"inputTokens":12,"outputTokens":7}}` + "\n"))
	}))
	defer upstream.Close()

	exec := NewCommandCodeExecutor(&config.Config{})
	auth := &cliproxyauth.Auth{
		ID:         "test-auth",
		Provider:   "commandcode",
		Metadata:   map[string]any{"api_key": "test-key", "base_url": upstream.URL},
		Attributes: map[string]string{"base_url": upstream.URL},
	}

	req := cliproxyexecutor.Request{
		Model:   "deepseek-v4-pro",
		Payload: []byte(`{"model":"deepseek-v4-pro","messages":[{"role":"user","content":"what is this project"}],"stream":true,"tools":[{"type":"function","function":{"name":"list_files","parameters":{"type":"object","properties":{"path":{"type":"string"}}}}}]}`),
	}
	opts := cliproxyexecutor.Options{
		Stream:          true,
		SourceFormat:    sdktranslator.FromString("openai"),
		OriginalRequest: req.Payload,
	}

	result, err := exec.ExecuteStream(context.Background(), auth, req, opts)
	if err != nil {
		t.Fatalf("ExecuteStream failed: %v", err)
	}

	var chunks []string
	for ch := range result.Chunks {
		if ch.Err != nil {
			t.Fatalf("stream error: %v", ch.Err)
		}
		if ch.Payload != nil {
			chunks = append(chunks, string(ch.Payload))
		}
	}

	joined := strings.Join(chunks, "\n")
	if !strings.Contains(joined, `"tool_calls":[{"index":0,"id":"call_list"`) {
		t.Fatalf("missing OpenAI tool call delta\nGot:\n%s", joined)
	}
	if !strings.Contains(joined, `"name":"list_files"`) {
		t.Fatalf("missing tool name\nGot:\n%s", joined)
	}
	if !strings.Contains(joined, `"arguments":"{\"path\":\".\"}"`) {
		t.Fatalf("missing tool arguments\nGot:\n%s", joined)
	}
	if !strings.Contains(joined, `"finish_reason":"tool_calls"`) {
		t.Fatalf("missing tool_calls finish reason\nGot:\n%s", joined)
	}
}

func TestCommandCodeExecutor_ExecuteStream_ResponsesFormatToolCall(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.Write([]byte(`{"type":"tool-call","toolCallId":"call_read","toolName":"read_file","input":{"filePath":"README.md"}}` + "\n"))
		w.Write([]byte(`{"type":"finish","finishReason":"tool-calls","totalUsage":{"inputTokens":11,"outputTokens":3}}` + "\n"))
	}))
	defer upstream.Close()

	exec := NewCommandCodeExecutor(&config.Config{})
	auth := &cliproxyauth.Auth{
		ID:         "test-auth",
		Provider:   "commandcode",
		Metadata:   map[string]any{"api_key": "test-key", "base_url": upstream.URL},
		Attributes: map[string]string{"base_url": upstream.URL},
	}

	req := cliproxyexecutor.Request{
		Model:   "deepseek-v4-pro",
		Payload: []byte(`{"model":"deepseek-v4-pro","input":"inspect","stream":true,"tools":[{"type":"function","name":"read_file","parameters":{"type":"object"}}]}`),
	}
	opts := cliproxyexecutor.Options{
		Stream:          true,
		SourceFormat:    sdktranslator.FromString("openai-response"),
		OriginalRequest: req.Payload,
	}

	result, err := exec.ExecuteStream(context.Background(), auth, req, opts)
	if err != nil {
		t.Fatalf("ExecuteStream failed: %v", err)
	}

	var chunks []string
	for ch := range result.Chunks {
		if ch.Err != nil {
			t.Fatalf("stream error: %v", ch.Err)
		}
		if ch.Payload != nil {
			chunks = append(chunks, string(ch.Payload))
		}
	}

	joined := strings.Join(chunks, "\n")
	if !strings.Contains(joined, `"type":"response.output_item.added"`) ||
		!strings.Contains(joined, `"type":"function_call"`) ||
		!strings.Contains(joined, `"call_id":"call_read"`) {
		t.Fatalf("missing Responses function_call events\nGot:\n%s", joined)
	}
	if !strings.Contains(joined, `"type":"response.function_call_arguments.done"`) {
		t.Fatalf("missing Responses function_call arguments done\nGot:\n%s", joined)
	}
	if !strings.Contains(joined, `"type":"response.completed"`) {
		t.Fatalf("missing Responses completed event\nGot:\n%s", joined)
	}
}

func TestCommandCodeExecutor_ExecuteStream_ClaudeFormat(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.Write([]byte(`{"type":"text-delta","text":"Hello"}` + "\n"))
		w.Write([]byte(`{"type":"finish","totalUsage":{"inputTokens":10,"outputTokens":5}}` + "\n"))
	}))
	defer upstream.Close()

	exec := NewCommandCodeExecutor(&config.Config{})
	auth := &cliproxyauth.Auth{
		ID:         "test-auth",
		Provider:   "commandcode",
		Metadata:   map[string]any{"api_key": "test-key", "base_url": upstream.URL},
		Attributes: map[string]string{"base_url": upstream.URL},
	}

	req := cliproxyexecutor.Request{
		Model:   "deepseek-v4-pro",
		Payload: []byte(`{"model":"deepseek-v4-pro","messages":[{"role":"user","content":"hi"}],"stream":true,"max_tokens":16}`),
	}
	opts := cliproxyexecutor.Options{
		Stream:          true,
		SourceFormat:    sdktranslator.FromString("claude"),
		OriginalRequest: req.Payload,
	}

	result, err := exec.ExecuteStream(context.Background(), auth, req, opts)
	if err != nil {
		t.Fatalf("ExecuteStream failed: %v", err)
	}

	var chunks []string
	for ch := range result.Chunks {
		if ch.Err != nil {
			t.Fatalf("stream error: %v", ch.Err)
		}
		if ch.Payload != nil {
			chunks = append(chunks, string(ch.Payload))
		}
	}

	joined := strings.Join(chunks, "\n")
	if !strings.Contains(joined, "event: content_block_delta") {
		t.Errorf("missing Claude content delta\nGot:\n%s", joined)
	}
	if !strings.Contains(joined, "event: message_stop") {
		t.Errorf("missing Claude message_stop\nGot:\n%s", joined)
	}
}

func TestCommandCodeExecutor_Execute_NonStreamResponsesFormat(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// /v1/generate is streaming-only; Execute() always opens a streaming
		// request and aggregates events internally.
		w.Header().Set("Content-Type", "text/event-stream")
		w.Write([]byte(`{"type":"text-delta","text":"Hello world"}` + "\n"))
		w.Write([]byte(`{"type":"finish","totalUsage":{"inputTokens":10,"outputTokens":5,"totalTokens":15,"inputTokenDetails":{"cacheReadTokens":3,"cacheWriteTokens":2}},"rawFinishReason":"end_turn"}` + "\n"))
	}))
	defer upstream.Close()

	exec := NewCommandCodeExecutor(&config.Config{})
	auth := &cliproxyauth.Auth{
		ID:         "test-auth",
		Provider:   "commandcode",
		Metadata:   map[string]any{"api_key": "test-key", "base_url": upstream.URL},
		Attributes: map[string]string{"base_url": upstream.URL},
	}

	req := cliproxyexecutor.Request{
		Model:   "deepseek-v4-pro",
		Payload: []byte(`{"model":"deepseek-v4-pro","input":"hi"}`),
	}
	opts := cliproxyexecutor.Options{
		SourceFormat:    sdktranslator.FromString("openai-response"),
		ResponseFormat:  sdktranslator.FromString("openai-response"),
		OriginalRequest: req.Payload,
	}

	result, err := exec.Execute(context.Background(), auth, req, opts)
	if err != nil {
		t.Fatalf("Execute failed: %v", err)
	}

	if got := ojson.GetBytes(result.Payload, "object").String(); got != "response" {
		t.Fatalf("object = %q, want response; payload=%s", got, string(result.Payload))
	}
	if got := ojson.GetBytes(result.Payload, "output.0.content.0.text").String(); got != "Hello world" {
		t.Fatalf("output text = %q, want Hello world; payload=%s", got, string(result.Payload))
	}
}

func TestCommandCodeExecutor_ExecuteStream_RawFinishReasonAndCacheWrite(t *testing.T) {
	// command-code@1.96.1: finish event may carry rawFinishReason instead of
	// finishReason, and inputTokenDetails.cacheWriteTokens.
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.Write([]byte(`{"type":"text-delta","text":"hi"}` + "\n"))
		w.Write([]byte(`{"type":"finish","totalUsage":{"inputTokens":9,"outputTokens":2,"inputTokenDetails":{"cacheReadTokens":4,"cacheWriteTokens":1}},"rawFinishReason":"end_turn"}` + "\n"))
	}))
	defer upstream.Close()

	exec := NewCommandCodeExecutor(&config.Config{})
	auth := &cliproxyauth.Auth{
		ID:         "test-auth",
		Provider:   "commandcode",
		Metadata:   map[string]any{"api_key": "test-key", "base_url": upstream.URL},
		Attributes: map[string]string{"base_url": upstream.URL},
	}

	req := cliproxyexecutor.Request{
		Model:   "deepseek-v4-pro",
		Payload: []byte(`{"model":"deepseek-v4-pro","messages":[{"role":"user","content":"hi"}],"stream":true}`),
	}
	opts := cliproxyexecutor.Options{
		Stream:          true,
		SourceFormat:    sdktranslator.FromString("openai"),
		OriginalRequest: req.Payload,
	}

	result, err := exec.ExecuteStream(context.Background(), auth, req, opts)
	if err != nil {
		t.Fatalf("ExecuteStream failed: %v", err)
	}

	var chunks []string
	for ch := range result.Chunks {
		if ch.Err != nil {
			t.Fatalf("stream error: %v", ch.Err)
		}
		if ch.Payload != nil {
			chunks = append(chunks, string(ch.Payload))
		}
	}

	joined := strings.Join(chunks, "\n")
	if !strings.Contains(joined, `"finish_reason":"stop"`) {
		t.Errorf("missing finish_reason from rawFinishReason fallback\nGot:\n%s", joined)
	}
	if !strings.Contains(joined, `"prompt_tokens_details":{"cached_tokens":4}`) {
		t.Errorf("missing cached token usage\nGot:\n%s", joined)
	}
}

func TestCommandCodeExecutor_buildRequestBody(t *testing.T) {
	exec := NewCommandCodeExecutor(&config.Config{})

	tests := []struct {
		name        string
		model       string
		payload     string
		srcFormat   string
		contains    []string
		notContains []string
	}{
		{
			name:      "basic openai request",
			payload:   `{"model":"test","messages":[{"role":"user","content":"hello"}],"stream":true}`,
			srcFormat: "openai",
			contains:  []string{`"type":"text"`, `"text":"hello"`, `"role":"user"`},
		},
		{
			name:      "config fields present",
			payload:   `{"model":"test","messages":[{"role":"user","content":"hi"}],"stream":true}`,
			srcFormat: "openai",
			contains:  []string{`"workingDir"`, `"date"`, `"isGitRepo"`},
		},
		{
			name:        "body shape matches official CLI",
			payload:     `{"model":"test","messages":[{"role":"user","content":"hi"}],"stream":true}`,
			srcFormat:   "openai",
			contains:    []string{`"permissionMode":"standard"`, `"tools":[]`, `"memory":null`, `"taste":null`, `"skills":null`, `"threadId":`},
			notContains: []string{`"mode":"tool-desc"`, `"environment":"production"`, `"temperature"`, `Node.js`},
		},
		{
			// config.environment mirrors buildServerConfig() → runtime.platform(),
			// i.e. the bare Node platform id (win32/darwin/linux), not the
			// "<platform>-<arch>, Node.js vX" descriptor the CLI stopped sending.
			name:      "config environment is the bare platform id",
			payload:   `{"model":"test","messages":[{"role":"user","content":"hi"}],"stream":true}`,
			srcFormat: "openai",
			contains:  []string{`"environment":"` + helps.CCSessionContextFor("").Environment + `"`},
		},
		{
			name:      "responses input handled",
			payload:   `{"model":"test","input":"hello world","stream":true}`,
			srcFormat: "openai-response",
			contains:  []string{`"type":"text"`, `"text":"hello world"`, `"role":"user"`},
		},
		{
			name:      "instructions extracted as system",
			payload:   `{"model":"test","input":"hi","instructions":"be helpful","stream":true}`,
			srcFormat: "openai-response",
			contains:  []string{`"system":"be helpful"`},
		},
		{
			name:      "openai tools passed through",
			payload:   `{"model":"test","messages":[{"role":"user","content":"inspect"}],"stream":true,"tools":[{"type":"function","function":{"name":"list_files","description":"List files","parameters":{"type":"object","properties":{"path":{"type":"string"}}}}}],"tool_choice":"auto","parallel_tool_calls":true}`,
			srcFormat: "openai",
			// command-code@1.96.1 toWireTools: {name, description, input_schema} only (no type:function)
			contains: []string{
				`"name":"list_files"`,
				`"description":"List files"`,
				`"input_schema":{"type":"object","properties":{"path":{"type":"string"}}}`,
				`"parallel_tool_calls":true`,
			},
			notContains: []string{`"type":"function","name":"list_files"`},
		},
		{
			name:        "billing model prefix stripped to canonical",
			model:       "anthropic:claude-sonnet-5",
			payload:     `{"model":"anthropic:claude-sonnet-5","messages":[{"role":"user","content":"hi"}],"stream":true}`,
			srcFormat:   "openai",
			contains:    []string{`"model":"claude-sonnet-5"`},
			notContains: []string{`"model":"anthropic:claude-sonnet-5"`},
		},
		{
			name:      "object tool choice passed through",
			payload:   `{"model":"test","messages":[{"role":"user","content":"inspect"}],"stream":true,"tools":[{"type":"function","function":{"name":"list_files","parameters":{"type":"object"}}}],"tool_choice":{"type":"function","function":{"name":"list_files"}}}`,
			srcFormat: "openai",
			contains:  []string{`"tool_choice":{"type":"function","function":{"name":"list_files"}}`},
		},
		{
			name:      "tool history converted",
			payload:   `{"model":"test","messages":[{"role":"assistant","content":"checking","tool_calls":[{"id":"call_read","type":"function","function":{"name":"read_file","arguments":"{\"filePath\":\"README.md\"}"}}]},{"role":"tool","tool_call_id":"call_read","content":"done"},{"role":"user","content":"continue"}],"stream":true}`,
			srcFormat: "openai",
			contains: []string{
				`"type":"tool-call"`,
				`"toolCallId":"call_read"`,
				`"toolName":"read_file"`,
				`"input":{"filePath":"README.md"}`,
				`"type":"tool-result"`,
				`"output":{"type":"text","value":"done"}`,
			},
		},
		{
			// Vision-capable model: the image block reaches the wire conversion.
			// (The harness default deepseek/deepseek-v4-pro is text-only and now
			// takes the stripImages path instead.)
			name:      "multimodal image_url converted to command-code wire image format",
			model:     "claude-sonnet-5",
			payload:   `{"model":"test","messages":[{"role":"user","content":[{"type":"text","text":"describe this"},{"type":"image_url","image_url":{"url":"data:image/png;base64,iVBORw0KGgo="}}]}],"stream":true}`,
			srcFormat: "openai",
			contains: []string{
				`"type":"text"`,
				`"text":"describe this"`,
				`"type":"image"`,
				`"image":"data:image/png;base64,iVBORw0KGgo="`,
				`"mimeType":"image/png"`,
			},
		},
		{
			name:      "anthropic multimodal image converted to command-code wire image format",
			model:     "claude-sonnet-5",
			payload:   `{"model":"test","messages":[{"role":"user","content":[{"type":"text","text":"describe this"},{"type":"image","source":{"type":"base64","media_type":"image/webp","data":"UklGRg=="}}]}],"stream":true}`,
			srcFormat: "openai",
			contains: []string{
				`"type":"text"`,
				`"text":"describe this"`,
				`"type":"image"`,
				`"image":"data:image/webp;base64,UklGRg=="`,
				`"mimeType":"image/webp"`,
			},
		},
		{
			name:        "reasoning_effort none omitted",
			model:       "claude-sonnet-5",
			payload:     `{"model":"test","messages":[{"role":"user","content":"hi"}],"reasoning_effort":"none","stream":true}`,
			srcFormat:   "openai",
			notContains: []string{`"reasoning_effort"`},
		},
		{
			name:        "responses reasoning effort none omitted",
			model:       "claude-sonnet-5",
			payload:     `{"model":"test","input":"hi","reasoning":{"effort":"none"},"instructions":"title","stream":true}`,
			srcFormat:   "openai-response",
			notContains: []string{`"reasoning_effort"`},
		},
		{
			name:      "reasoning_effort minimal mapped to low",
			payload:   `{"model":"test","messages":[{"role":"user","content":"hi"}],"reasoning_effort":"minimal","stream":true}`,
			srcFormat: "openai",
			contains:  []string{`"reasoning_effort":"low"`},
		},
		{
			name:      "reasoning_effort auto mapped to high",
			payload:   `{"model":"test","messages":[{"role":"user","content":"hi"}],"reasoning_effort":"auto","stream":true}`,
			srcFormat: "openai",
			contains:  []string{`"reasoning_effort":"high"`},
		},
		{
			name:      "reasoning_effort high passed through",
			payload:   `{"model":"test","messages":[{"role":"user","content":"hi"}],"reasoning_effort":"high","stream":true}`,
			srcFormat: "openai",
			contains:  []string{`"reasoning_effort":"high"`},
		},
		{
			name:        "model suffix low sets reasoning_effort and strips suffix from model",
			model:       "meta/muse-spark-1.2-contributor(low)",
			payload:     `{"model":"meta/muse-spark-1.2-contributor(low)","messages":[{"role":"user","content":"hi"}],"stream":true}`,
			srcFormat:   "openai",
			contains:    []string{`"model":"meta/muse-spark-1.2-contributor"`, `"reasoning_effort":"low"`},
			notContains: []string{`"model":"meta/muse-spark-1.2-contributor(low)"`},
		},
		{
			name:        "model suffix budget sets reasoning_effort and strips suffix from model",
			model:       "meta/muse-spark-1.2-contributor(16384)",
			payload:     `{"model":"meta/muse-spark-1.2-contributor(16384)","messages":[{"role":"user","content":"hi"}],"stream":true}`,
			srcFormat:   "openai",
			contains:    []string{`"model":"meta/muse-spark-1.2-contributor"`, `"reasoning_effort":"high"`},
			notContains: []string{`"model":"meta/muse-spark-1.2-contributor(16384)"`},
		},
		{
			name:        "model suffix none omits reasoning_effort and strips suffix from model",
			model:       "meta/muse-spark-1.2-contributor(none)",
			payload:     `{"model":"meta/muse-spark-1.2-contributor(none)","messages":[{"role":"user","content":"hi"}],"stream":true}`,
			srcFormat:   "openai",
			contains:    []string{`"model":"meta/muse-spark-1.2-contributor"`},
			notContains: []string{`"reasoning_effort"`, `(none)`},
		},
		{
			name:        "model suffix off on MiMo sends reasoning_effort off",
			model:       "xiaomi/mimo-v2.6-pro(off)",
			payload:     `{"model":"xiaomi/mimo-v2.6-pro(off)","messages":[{"role":"user","content":"hi"}],"stream":true}`,
			srcFormat:   "openai",
			contains:    []string{`"model":"xiaomi/mimo-v2.6-pro"`, `"reasoning_effort":"off"`},
			notContains: []string{`(off)`},
		},
		{
			name:      "reasoning_effort none on MiMo sends reasoning_effort off",
			model:     "xiaomi/mimo-v2.6-flash",
			payload:   `{"model":"xiaomi/mimo-v2.6-flash","messages":[{"role":"user","content":"hi"}],"reasoning_effort":"none","stream":true}`,
			srcFormat: "openai",
			contains:  []string{`"reasoning_effort":"off"`},
		},
		{
			name:      "reasoning_effort off on DeepSeek sends reasoning_effort off",
			model:     "deepseek/deepseek-v4.1-flash",
			payload:   `{"model":"deepseek/deepseek-v4.1-flash","messages":[{"role":"user","content":"hi"}],"reasoning_effort":"off","stream":true}`,
			srcFormat: "openai",
			contains:  []string{`"reasoning_effort":"off"`},
		},
		{
			name:        "model suffix off on a model without an off effort omits reasoning_effort",
			model:       "claude-sonnet-5(off)",
			payload:     `{"model":"claude-sonnet-5(off)","messages":[{"role":"user","content":"hi"}],"stream":true}`,
			srcFormat:   "openai",
			contains:    []string{`"model":"claude-sonnet-5"`},
			notContains: []string{`"reasoning_effort"`, `(off)`},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			model := tt.model
			if model == "" {
				model = "deepseek/deepseek-v4-pro"
			}
			req := cliproxyexecutor.Request{
				Model:   model,
				Payload: []byte(tt.payload),
			}
			opts := cliproxyexecutor.Options{
				Stream:       true,
				SourceFormat: sdktranslator.FromString(tt.srcFormat),
			}
			body := exec.buildRequestBody(req, opts, nil)
			bodyStr := string(body)
			for _, c := range tt.contains {
				if !strings.Contains(bodyStr, c) {
					t.Errorf("%s: missing %q\nGot: %s", tt.name, c, bodyStr)
				}
			}
			for _, c := range tt.notContains {
				if strings.Contains(bodyStr, c) {
					t.Errorf("%s: unexpected %q\nGot: %s", tt.name, c, bodyStr)
				}
			}
		})
	}
}

func TestClampCommandCodeMaxTokens(t *testing.T) {
	tests := []struct {
		name      string
		model     string
		maxTokens int64
		want      int64
	}{
		// The /v1/generate schema caps params.max_tokens at 200000; a
		// Codex-style max_output_tokens of 384000 must be clamped, not sent.
		{"oversized request clamped to schema ceiling", "deepseek/deepseek-v4.1-flash", 384000, ccMaxOutputTokens},
		{"exactly at the ceiling is preserved", "deepseek/deepseek-v4.1-flash", 200000, 200000},
		{"under the ceiling is preserved", "deepseek/deepseek-v4.1-flash", 32000, 32000},
		// Catalog entries that advertise maxOutputTokens cap below the schema limit.
		{"model cap wins over schema ceiling", "Qwen/Qwen3.8-27B", 384000, 32768},
		{"model cap leaves smaller requests alone", "Qwen/Qwen3.8-27B", 4096, 4096},
		{"model cap is exact at the boundary", "z-ai/glm-5.3-flash", 131072, 131072},
		{"GLM-5.4 cap clamps below the schema ceiling", "zai-org/GLM-5.4", 384000, 128000},
		// mistral-large-4 advertises 262144, above the schema ceiling, so the
		// schema ceiling is the effective limit.
		{"schema ceiling wins over a higher model cap", "mistral/mistral-large-4", 384000, ccMaxOutputTokens},
		// Models without a catalog maxOutputTokens still get the schema clamp.
		// claude-sonnet-5 also exists in the Claude catalog with a 128000 cap;
		// the commandcode catalog must be consulted, not a cross-provider match.
		{"uncapped model clamped to schema ceiling", "claude-sonnet-5", 1000000, ccMaxOutputTokens},
		{"gpt-5.5 clamped to schema ceiling", "gpt-5.5", 1000000, ccMaxOutputTokens},
		{"unknown model clamped to schema ceiling", "some/unknown-model", 900000, ccMaxOutputTokens},
		// Non-positive values fall back to the CLI default.
		{"zero falls back to the CLI default", "claude-sonnet-5", 0, ccDefaultMaxTokens},
		{"negative falls back to the CLI default", "claude-sonnet-5", -5, ccDefaultMaxTokens},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := clampCommandCodeMaxTokens(tt.model, tt.maxTokens); got != tt.want {
				t.Errorf("clampCommandCodeMaxTokens(%q, %d) = %d, want %d", tt.model, tt.maxTokens, got, tt.want)
			}
		})
	}
}

// TestCommandCodeExecutor_buildRequestBody_MaxTokensClamp reproduces the
// reported failure: a /v1/responses client sending max_output_tokens=384000
// reached /v1/generate unclamped and was rejected with
// 'Too big: expected number to be <=200000 at "params.max_tokens"'.
func TestCommandCodeExecutor_buildRequestBody_MaxTokensClamp(t *testing.T) {
	exec := NewCommandCodeExecutor(&config.Config{})

	tests := []struct {
		name      string
		model     string
		payload   string
		srcFormat string
		want      int64
	}{
		{
			name:      "responses max_output_tokens over the schema ceiling",
			model:     "deepseek/deepseek-v4.1-flash",
			payload:   `{"model":"deepseek/deepseek-v4.1-flash","input":"hi","stream":true,"max_output_tokens":384000}`,
			srcFormat: "openai-response",
			want:      ccMaxOutputTokens,
		},
		{
			name:      "chat max_tokens over the schema ceiling",
			model:     "claude-sonnet-5",
			payload:   `{"model":"claude-sonnet-5","messages":[{"role":"user","content":"hi"}],"stream":true,"max_tokens":1000000}`,
			srcFormat: "openai",
			want:      ccMaxOutputTokens,
		},
		{
			name:      "capped catalog model clamps below the schema ceiling",
			model:     "Qwen/Qwen3.8-27B",
			payload:   `{"model":"Qwen/Qwen3.8-27B","messages":[{"role":"user","content":"hi"}],"stream":true,"max_tokens":300000}`,
			srcFormat: "openai",
			want:      32768,
		},
		{
			name:      "normal request passes through",
			model:     "claude-sonnet-5",
			payload:   `{"model":"claude-sonnet-5","messages":[{"role":"user","content":"hi"}],"stream":true,"max_tokens":4096}`,
			srcFormat: "openai",
			want:      4096,
		},
		{
			name:      "missing limit uses the CLI default",
			model:     "claude-sonnet-5",
			payload:   `{"model":"claude-sonnet-5","messages":[{"role":"user","content":"hi"}],"stream":true}`,
			srcFormat: "openai",
			want:      ccDefaultMaxTokens,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := cliproxyexecutor.Request{
				Model:   tt.model,
				Payload: []byte(tt.payload),
			}
			opts := cliproxyexecutor.Options{
				Stream:       true,
				SourceFormat: sdktranslator.FromString(tt.srcFormat),
			}
			body := exec.buildRequestBody(req, opts, nil)
			got := ojson.GetBytes(body, "params.max_tokens").Int()
			if got != tt.want {
				t.Fatalf("params.max_tokens = %d, want %d; body=%s", got, tt.want, body)
			}
			if got > ccMaxOutputTokens {
				t.Fatalf("params.max_tokens = %d exceeds the upstream schema ceiling %d", got, ccMaxOutputTokens)
			}
		})
	}
}

func TestCanonicalizeCommandCodeModel(t *testing.T) {
	tests := []struct {
		in   string
		want string
	}{
		{"claude-sonnet-5", "claude-sonnet-5"},
		{"anthropic:claude-sonnet-5", "claude-sonnet-5"},
		{"openai:gpt-5.6-sol", "gpt-5.6-sol"},
		{"claude-haiku-4-5", "claude-haiku-4-5-20251001"},
		{"claude-opus-4-6", "claude-opus-4-7"},
		{"claude-sonnet-4-6-20260215", "claude-sonnet-4-6"},
		{"claude-sonnet-4-6@20260215", "claude-sonnet-4-6"},
		{"claude-fable-5-1", "claude-fable-5-1"},
		{"claude-fable-5-2", "claude-fable-5-2"},
		// The trailing "-5" of the 5.5 ids must not be mistaken for an
		// 8-digit date suffix.
		{"claude-sonnet-5-5", "claude-sonnet-5-5"},
		{"claude-opus-5-5", "claude-opus-5-5"},
		{"claude-haiku-5-5", "claude-haiku-5-5"},
		{"anthropic:claude-sonnet-5-5", "claude-sonnet-5-5"},
		{"gpt-6.1-sol", "gpt-6.1-sol"},
		{"gpt-6.2-astra", "gpt-6.2-astra"},
		{"deepseek/deepseek-v4.1-flash-fast", "deepseek/deepseek-v4.1-flash-fast"},
		{"deepseek/deepseek-v4.1-flash-ultrafast", "deepseek/deepseek-v4.1-flash-ultrafast"},
		{"inclusionai/ling-3.1-flash", "inclusionai/ling-3.1-flash"},
		{"inclusionai/ling-3.1-flash-1019", "inclusionai/ling-3.1-flash-1019"},
		{"Qwen/Qwen3.8-Max-Prime", "Qwen/Qwen3.8-Max-Prime"},
		{"Qwen/Qwen4-Max", "Qwen/Qwen4-Max"},
		{"google/gemini-4-argon", "google/gemini-4-argon"},
		{"google/gemini-4-carbon", "google/gemini-4-carbon"},
		{"nvidia/nemotron-3.5-super-vl", "nvidia/nemotron-3.5-super-vl"},
		{"mistral/mistral-large-4", "mistral/mistral-large-4"},
		{"meta/muse-spark-open", "meta/muse-spark-open"},
		{"meta/muse-wonder-1.0", "meta/muse-wonder-1.0"},
		{"meta/muse-ember", "meta/muse-ember"},
		{"stealth/glyph-cluster:free", "stealth/glyph-cluster:free"},
		{"minimax/minimax-m3.1-flash", "minimax/minimax-m3.1-flash"},
		{"ornith/ornith-1.5-122b", "ornith/ornith-1.5-122b"},
		{"moonshotai/Kimi-K3.1-Pro", "moonshotai/Kimi-K3.1-Pro"},
		{"tencent/hy4", "tencent/hy4"},
		{"zai-org/GLM-5.4", "zai-org/GLM-5.4"},
		{"minimax/minimax-m4", "minimax/minimax-m4"},
		{"stepfun/Step-5", "stepfun/Step-5"},
		{"google/gemini-4-neon", "google/gemini-4-neon"},
		{"thinkingmachines/inkling-2-mini", "thinkingmachines/inkling-2-mini"},
		{"thinkingmachines/inkling-2-small", "thinkingmachines/inkling-2-small"},
		{"recursive/flint-v1.1:free", "recursive/flint-v1.1:free"},
		{"reflection/beam-contributor:free", "reflection/beam-contributor:free"},
		{"stealth/tinsel-alpha:free", "stealth/tinsel-alpha:free"},
		{"stealth/crux-alpha:free", "stealth/crux-alpha:free"},
		{"amazon/ergo-1.0", "amazon/ergo-1.0"},
		{"subquadratic/subq-savant-1.4", "subquadratic/subq-savant-1.4"},
		// The M3.1 preview id was renamed in 1.88.0.
		{"minimax/minimax-m3.1-flash-preview", "minimax/minimax-m3.1-flash"},
		{"minimax/minimax-m3.1-flash-preview:free", "minimax/minimax-m3.1-flash:free"},
		// Hidden catalog ids are not advertised, so they pass through unchanged
		// (only the legacy alias map still rewrites tencent/HY3).
		{"inclusionai/ling-3.1-flash:free", "inclusionai/ling-3.1-flash:free"},
		{"tencent/HY3", "tencent/Hy3"},
		{"reflection/beam:free", "reflection/beam:free"},
		{"poolside/laguna-s-2.1-free", "poolside/laguna-s-2.1-free"},
		// Ids hidden in 1.88.0 are no longer canonicalized to a catalog spelling.
		{"xiaomi/mimo-v2.5", "xiaomi/mimo-v2.5"},
		// Ids hidden in 1.96.1 pass through unchanged.
		{"stepfun/Step-5-Preview", "stepfun/Step-5-Preview"},
		{"thinkingmachines/inkling-2-small:free", "thinkingmachines/inkling-2-small:free"},
		{"recursive/flint-v1.0:free", "recursive/flint-v1.0:free"},
		// Catalog casing is restored for ids the client sent lower-cased.
		{"Minimaxai/minimax-m3", "MiniMaxAI/MiniMax-M3"},
		{"google/gemini-3.8-flash", "google/gemini-3.8-flash"},
		{"deepseek/deepseek-v4-pro", "deepseek/deepseek-v4-pro"},
		{"deepseek/deepseek-v4-flash-fast", "deepseek/deepseek-v4-flash-fast"},
		{"z-ai/glm-5.3-flash", "z-ai/glm-5.3-flash"},
		{"Qwen/Qwen3.8-Max-0902", "Qwen/Qwen3.8-Max-0902"},
		{"anthropic:claude-sonnet-5(high)", "claude-sonnet-5"},
	}
	for _, tt := range tests {
		if got := canonicalizeCommandCodeModel(tt.in); got != tt.want {
			t.Errorf("canonicalizeCommandCodeModel(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

func TestCommandCodeExecutor_injectHeaders_CLIpfingerprint(t *testing.T) {
	exec := NewCommandCodeExecutor(&config.Config{})
	auth := &cliproxyauth.Auth{
		ID:         "test-auth",
		Provider:   "commandcode",
		Attributes: map[string]string{"api_key": "test-key"},
	}

	httpReq, err := http.NewRequest(http.MethodPost, "https://api.commandcode.ai/v1/generate", nil)
	if err != nil {
		t.Fatalf("failed to create request: %v", err)
	}
	exec.injectHeaders(httpReq, auth, false)

	// Verify x-* headers are stored in lowercase (not Go's Title-Case canonicalization).
	// Note: Header.Get() canonicalizes the key, so we use bracket notation.
	getLower := func(key string) string {
		vals, ok := httpReq.Header[key]
		if !ok || len(vals) == 0 {
			return ""
		}
		return vals[0]
	}
	for _, lowerKey := range []string{"x-cli-environment", "x-command-code-version", "x-session-id", "x-project-slug", "x-taste-learning", "traceparent", "accept", "accept-language", "accept-encoding"} {
		if v := getLower(lowerKey); v == "" {
			t.Errorf("missing required CLI header %q (lowercase)", lowerKey)
		}
	}

	if got := getLower("x-command-code-version"); got != helps.CCCLIVersion {
		t.Errorf("x-command-code-version = %q, want %s", got, helps.CCCLIVersion)
	}
	if got := getLower("x-cli-environment"); got != "production" {
		t.Errorf("x-cli-environment = %q, want production", got)
	}
	if got := getLower("x-taste-learning"); got != "true" {
		t.Errorf("x-taste-learning = %q, want true", got)
	}
	// INTERNAL_TEAM_FLAG_HEADER ("x-co-flag") was dropped from the CLI in
	// 1.44.0; sending it would mark the request as a non-CLI client.
	if got := getLower("x-co-flag"); got != "" {
		t.Errorf("x-co-flag = %q, want empty (removed from CLI in 1.44.0)", got)
	}
	// Optional headers from command-code@1.96.1: only sent when configured.
	if got := getLower("x-oss-primary-provider"); got != "" {
		t.Errorf("x-oss-primary-provider = %q, want empty by default", got)
	}
	if got := getLower("x-cmd-zdr"); got != "" {
		t.Errorf("x-cmd-zdr = %q, want empty by default", got)
	}
	// x-cmd-provider-deepseek-internal was dropped from the CLI header set
	// in 1.91.1; sending it would mark the request as a non-CLI client.
	if got := getLower("x-cmd-provider-deepseek-internal"); got != "" {
		t.Errorf("x-cmd-provider-deepseek-internal = %q, want empty (removed from CLI in 1.91.1)", got)
	}
	// x-cli-surface is only set by the CLI's alternate front-ends (`cmd acp`,
	// `cmd rpc`); the regular chat path never sets it, so it must be absent.
	if got := getLower("x-cli-surface"); got != "" {
		t.Errorf("x-cli-surface = %q, want empty by default", got)
	}
	// x-project-slug should match the seeded session project name (not a hard-coded
	// "workspace" when session context is available).
	if got := getLower("x-project-slug"); got == "" {
		t.Errorf("x-project-slug is empty")
	}
	// Non-stream requests should send full accept-encoding (matching undici).
	if got := getLower("accept-encoding"); got != "gzip, deflate, br" {
		t.Errorf("accept-encoding = %q, want \"gzip, deflate, br\"", got)
	}
	// Authorization uses Title-Case (matching official CLI), so Get() works.
	if got := httpReq.Header.Get("Authorization"); got != "Bearer test-key" {
		t.Errorf("Authorization = %q, want Bearer test-key", got)
	}
	// User-Agent must match the official CLI (lowercase "cli") to avoid the
	// server-side "Proxy use detected" rejection.
	if got := getLower("User-Agent"); got != "cli" {
		t.Errorf("User-Agent = %q, want cli", got)
	}

	// Verify no Title-Case duplicates exist for the x-* headers.
	// (User-Agent's canonical form is itself "User-Agent" with caps, so it is
	// always present and excluded from this check.)
	for _, titleKey := range []string{"X-Cli-Environment", "X-Cli-Surface", "X-Command-Code-Version", "X-Session-Id", "X-Project-Slug", "X-Taste-Learning", "Traceparent"} {
		if _, ok := httpReq.Header[titleKey]; ok {
			t.Errorf("Title-Case header key %q should not exist (use lowercase)", titleKey)
		}
	}

	// Stream requests should use accept-encoding: identity.
	streamReq, errStream := http.NewRequest(http.MethodPost, "https://api.commandcode.ai/v1/generate", nil)
	if errStream != nil {
		t.Fatalf("failed to create stream request: %v", errStream)
	}
	exec.injectHeaders(streamReq, auth, true)
	if got := getLowerFromReq(streamReq, "accept-encoding"); got != "identity" {
		t.Errorf("stream accept-encoding = %q, want identity", got)
	}

	// Session id must be stable across requests for the same api key
	// (official CLI reuses one session for the process lifetime).
	session1 := getLower("x-session-id")
	httpReq2, _ := http.NewRequest(http.MethodPost, "https://api.commandcode.ai/v1/generate", nil)
	exec.injectHeaders(httpReq2, auth, false)
	session2 := getLowerFromReq(httpReq2, "x-session-id")
	if session1 == "" || session1 != session2 {
		t.Errorf("x-session-id not stable across requests: %q vs %q", session1, session2)
	}

	// Optional headers when auth attributes are set (mirrors env flags in CLI).
	authWithOpts := &cliproxyauth.Auth{
		ID:       "test-auth-opts",
		Provider: "commandcode",
		Attributes: map[string]string{
			"api_key":                        "test-key",
			"oss_primary_provider":           "openrouter",
			"cmd_zdr":                        "1",
			"cmd_provider_deepseek_internal": "1",
		},
	}
	httpReq3, _ := http.NewRequest(http.MethodPost, "https://api.commandcode.ai/v1/generate", nil)
	exec.injectHeaders(httpReq3, authWithOpts, false)
	if got := getLowerFromReq(httpReq3, "x-oss-primary-provider"); got != "openrouter" {
		t.Errorf("x-oss-primary-provider = %q, want openrouter", got)
	}
	if got := getLowerFromReq(httpReq3, "x-cmd-zdr"); got != "1" {
		t.Errorf("x-cmd-zdr = %q, want 1", got)
	}
	if got := getLowerFromReq(httpReq3, "x-cmd-provider-deepseek-internal"); got != "" {
		t.Errorf("x-cmd-provider-deepseek-internal = %q, want empty (removed from CLI in 1.91.1)", got)
	}

	// x-cli-surface is opt-in: a credential may pin the surface the CLI would
	// have advertised (e.g. "acp" for `cmd acp`).
	authWithSurface := &cliproxyauth.Auth{
		ID:       "test-auth-surface",
		Provider: "commandcode",
		Attributes: map[string]string{
			"api_key":     "test-key",
			"cli_surface": "acp",
		},
	}
	httpReq4, _ := http.NewRequest(http.MethodPost, "https://api.commandcode.ai/v1/generate", nil)
	exec.injectHeaders(httpReq4, authWithSurface, false)
	if got := getLowerFromReq(httpReq4, "x-cli-surface"); got != "acp" {
		t.Errorf("x-cli-surface = %q, want acp", got)
	}
}

func getLowerFromReq(req *http.Request, key string) string {
	vals, ok := req.Header[key]
	if !ok || len(vals) == 0 {
		return ""
	}
	return vals[0]
}

func TestCommandCodeExecutor_ExecuteStream_ToolResultAndStructuredError(t *testing.T) {
	// Tests server-side tool-result event is safely consumed without erroring,
	// and verifies parseCommandCodeStreamErrorMessage parses embedded JSON errors.
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.Write([]byte(`{"type":"tool-result","toolCallId":"call_fetch","toolName":"web_fetch","output":{"type":"text","value":"content"}}` + "\n"))
		w.Write([]byte(`{"type":"text-delta","text":"Result received."}` + "\n"))
		w.Write([]byte(`{"type":"finish","finishReason":"end_turn","totalUsage":{"inputTokens":15,"outputTokens":5}}` + "\n"))
	}))
	defer upstream.Close()

	exec := NewCommandCodeExecutor(&config.Config{})
	auth := &cliproxyauth.Auth{
		ID:         "test-auth",
		Provider:   "commandcode",
		Metadata:   map[string]any{"api_key": "test-key", "base_url": upstream.URL},
		Attributes: map[string]string{"base_url": upstream.URL},
	}

	req := cliproxyexecutor.Request{
		Model:   "deepseek/deepseek-v4-pro",
		Payload: []byte(`{"model":"deepseek-v4-pro","messages":[{"role":"user","content":"fetch web"}],"stream":true}`),
	}
	opts := cliproxyexecutor.Options{
		Stream:          true,
		SourceFormat:    sdktranslator.FromString("openai"),
		OriginalRequest: req.Payload,
	}

	result, err := exec.ExecuteStream(context.Background(), auth, req, opts)
	if err != nil {
		t.Fatalf("ExecuteStream failed: %v", err)
	}

	var chunks []string
	for ch := range result.Chunks {
		if ch.Err != nil {
			t.Fatalf("unexpected chunk error: %v", ch.Err)
		}
		if ch.Payload != nil {
			chunks = append(chunks, string(ch.Payload))
		}
	}
	joined := strings.Join(chunks, "\n")
	if !strings.Contains(joined, "Result received.") {
		t.Errorf("missing text delta after tool-result: %s", joined)
	}

	// Verify parseCommandCodeStreamErrorMessage with embedded JSON
	plainErr := parseCommandCodeStreamErrorMessage([]byte(`{"type":"error","error":"plain message"}`))
	if plainErr != "plain message" {
		t.Errorf("got %q, want 'plain message'", plainErr)
	}
	embeddedErr := parseCommandCodeStreamErrorMessage([]byte(`{"type":"error","error":"500 {\"error\":{\"message\":\"quota exceeded\"}}"}`))
	if embeddedErr != "quota exceeded" {
		t.Errorf("got %q, want 'quota exceeded'", embeddedErr)
	}
}

func TestCommandCodeExecutor_ExecuteStream_ProviderMetadataIgnored(t *testing.T) {
	// command-code@1.96.1 consumeStream handles a "provider-metadata" event
	// (providerMetadata.anthropic usage → cacheWriteTokens1h) as informational
	// only. The proxy must skip it without erroring and still complete.
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.Write([]byte(`{"type":"text-start"}` + "\n"))
		w.Write([]byte(`{"type":"text-delta","text":"hi"}` + "\n"))
		w.Write([]byte(`{"type":"provider-metadata","providerMetadata":{"anthropic":{"usage":{"cache_creation":{"ephemeral_1h_input_tokens":7}}}}}` + "\n"))
		w.Write([]byte(`{"type":"file"}` + "\n"))
		w.Write([]byte(`{"type":"source"}` + "\n"))
		w.Write([]byte(`{"type":"text-delta","text":" there"}` + "\n"))
		w.Write([]byte(`{"type":"finish","finishReason":"end_turn","totalUsage":{"inputTokens":10,"outputTokens":2}}` + "\n"))
	}))
	defer upstream.Close()

	exec := NewCommandCodeExecutor(&config.Config{})
	auth := &cliproxyauth.Auth{
		ID:         "test-auth",
		Provider:   "commandcode",
		Metadata:   map[string]any{"api_key": "test-key", "base_url": upstream.URL},
		Attributes: map[string]string{"base_url": upstream.URL},
	}

	req := cliproxyexecutor.Request{
		Model:   "deepseek/deepseek-v4-pro",
		Payload: []byte(`{"model":"deepseek-v4-pro","messages":[{"role":"user","content":"hi"}],"stream":true}`),
	}
	opts := cliproxyexecutor.Options{
		Stream:          true,
		SourceFormat:    sdktranslator.FromString("openai"),
		OriginalRequest: req.Payload,
	}

	result, err := exec.ExecuteStream(context.Background(), auth, req, opts)
	if err != nil {
		t.Fatalf("ExecuteStream failed: %v", err)
	}

	var chunks []string
	for ch := range result.Chunks {
		if ch.Err != nil {
			t.Fatalf("unexpected chunk error: %v", ch.Err)
		}
		if ch.Payload != nil {
			chunks = append(chunks, string(ch.Payload))
		}
	}
	joined := strings.Join(chunks, "\n")
	if !strings.Contains(joined, "hi") {
		t.Errorf("missing text around provider-metadata: %s", joined)
	}
	if !strings.Contains(joined, `"finish_reason":"stop"`) {
		t.Errorf("stream did not complete after provider-metadata: %s", joined)
	}
}

// TestCommandCodeExecutor_ExecuteStream_CacheWriteTokensEvent covers the
// "cache-write-tokens" stream event: consumeStream captures it and merges it
// into usage only when the finish event carried no cacheWriteTokens. The proxy
// previously dropped the event entirely.
func TestCommandCodeExecutor_ExecuteStream_CacheWriteTokensEvent(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.Write([]byte(`{"type":"text-delta","text":"hi"}` + "\n"))
		w.Write([]byte(`{"type":"cache-write-tokens","cacheWriteTokens":11}` + "\n"))
		w.Write([]byte(`{"type":"finish","finishReason":"end_turn","totalUsage":{"inputTokens":9,"outputTokens":2}}` + "\n"))
	}))
	defer upstream.Close()

	exec := NewCommandCodeExecutor(&config.Config{})
	auth := &cliproxyauth.Auth{
		ID:         "test-auth",
		Provider:   "commandcode",
		Metadata:   map[string]any{"api_key": "test-key", "base_url": upstream.URL},
		Attributes: map[string]string{"base_url": upstream.URL},
	}

	req := cliproxyexecutor.Request{
		Model:   "deepseek/deepseek-v4-pro",
		Payload: []byte(`{"model":"deepseek-v4-pro","messages":[{"role":"user","content":"hi"}],"stream":true}`),
	}
	opts := cliproxyexecutor.Options{
		Stream:          true,
		SourceFormat:    sdktranslator.FromString("openai"),
		OriginalRequest: req.Payload,
	}

	result, err := exec.ExecuteStream(context.Background(), auth, req, opts)
	if err != nil {
		t.Fatalf("ExecuteStream failed: %v", err)
	}

	var chunks []string
	for ch := range result.Chunks {
		if ch.Err != nil {
			t.Fatalf("unexpected chunk error: %v", ch.Err)
		}
		if ch.Payload != nil {
			chunks = append(chunks, string(ch.Payload))
		}
	}
	joined := strings.Join(chunks, "\n")
	if !strings.Contains(joined, `"finish_reason":"stop"`) {
		t.Errorf("stream did not complete after cache-write-tokens: %s", joined)
	}
}

func TestCommandCodeCacheWriteTokens(t *testing.T) {
	tests := []struct {
		name string
		line string
		want int64
	}{
		{name: "valid count", line: `{"type":"cache-write-tokens","cacheWriteTokens":11}`, want: 11},
		{name: "zero ignored", line: `{"type":"cache-write-tokens","cacheWriteTokens":0}`, want: 0},
		{name: "negative ignored", line: `{"type":"cache-write-tokens","cacheWriteTokens":-3}`, want: 0},
		{name: "string ignored", line: `{"type":"cache-write-tokens","cacheWriteTokens":"12"}`, want: 0},
		{name: "absent ignored", line: `{"type":"cache-write-tokens"}`, want: 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := commandCodeCacheWriteTokens([]byte(tt.line)); got != tt.want {
				t.Errorf("commandCodeCacheWriteTokens = %d, want %d", got, tt.want)
			}
		})
	}
}

func TestMapCommandCodeFinishReason(t *testing.T) {
	tests := []struct {
		name        string
		reason      string
		sawToolCall bool
		want        string
	}{
		// 1.96.1 isRefusalFinishReason covers refusal/content_filter/content-filter.
		{name: "refusal", reason: "refusal", want: "content_filter"},
		{name: "content_filter", reason: "content_filter", want: "content_filter"},
		{name: "content-filter", reason: "content-filter", want: "content_filter"},
		{name: "refusal with whitespace", reason: " REFUSAL ", want: "content_filter"},
		{name: "tool calls", reason: "tool-calls", want: "tool_calls"},
		{name: "tool_calls seen", reason: "tool_calls", want: "tool_calls"},
		{name: "length", reason: "length", want: "length"},
		{name: "max_tokens", reason: "max_tokens", want: "length"},
		{name: "end_turn", reason: "end_turn", want: "stop"},
		{name: "empty with tool call", reason: "", sawToolCall: true, want: "tool_calls"},
		{name: "empty", reason: "", want: "stop"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := mapCommandCodeFinishReason(tt.reason, tt.sawToolCall); got != tt.want {
				t.Errorf("mapCommandCodeFinishReason(%q, %v) = %q, want %q", tt.reason, tt.sawToolCall, got, tt.want)
			}
		})
	}
}

func TestCommandCodeEventFinishReason(t *testing.T) {
	tests := []struct {
		name string
		line string
		want string
	}{
		{
			name: "finishReason drives the mapping",
			line: `{"type":"finish","finishReason":"tool-calls","rawFinishReason":"end_turn"}`,
			want: "tool_calls",
		},
		{
			name: "rawFinishReason is the fallback",
			line: `{"type":"finish","rawFinishReason":"max_tokens"}`,
			want: "length",
		},
		{
			// consumedStopReason checks both fields before mapping finishReason.
			name: "refusal in rawFinishReason wins",
			line: `{"type":"finish","finishReason":"tool-calls","rawFinishReason":"refusal"}`,
			want: "content_filter",
		},
		{
			name: "refusal in finishReason wins",
			line: `{"type":"finish","finishReason":"refusal","rawFinishReason":"end_turn"}`,
			want: "content_filter",
		},
		{
			name: "no reasons",
			line: `{"type":"finish"}`,
			want: "stop",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := commandCodeEventFinishReason([]byte(tt.line), false); got != tt.want {
				t.Errorf("commandCodeEventFinishReason = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestCanonicalizeCommandCodeModel_UnknownIDs(t *testing.T) {
	tests := []struct{ in, want string }{
		// canonicalizeModelId falls back to the original id when the
		// date-stripped form is still unknown (command-code@1.96.1).
		{"unknown-model-20250101", "unknown-model-20250101"},
		{"acme/model-x@20250101", "acme/model-x@20250101"},
		{"claude-sonnet-4-6-20260215", "claude-sonnet-4-6"},
		// Hidden catalog ids resolve case-insensitively like findCatalogModel.
		{"XIAOMI/MIMO-V2.5-PRO", "xiaomi/mimo-v2.5-pro"},
		{"TENCENT/HY3", "tencent/Hy3"},
		{"STEALTH/TINSEL-ALPHA:FREE", "stealth/tinsel-alpha:free"},
		// Remote-effective-catalog additions (muse-ember-1.1 family).
		{"Meta/Muse-Ember-1.1:Free", "meta/muse-ember-1.1:free"},
		{"meta/muse-ember-1.1", "meta/muse-ember-1.1"},
		{"subquadratic/subq-savant-1.4:free", "subquadratic/subq-savant-1.4:free"},
	}
	for _, tt := range tests {
		if got := canonicalizeCommandCodeModel(tt.in); got != tt.want {
			t.Errorf("canonicalizeCommandCodeModel(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
	// Hidden catalog caps participate in the max_tokens clamp.
	if got := clampCommandCodeMaxTokens("poolside/laguna-s-2.1-free", 100000); got != 32768 {
		t.Errorf("clampCommandCodeMaxTokens(hidden laguna) = %d, want 32768", got)
	}
}

func TestCommandCodeExecutor_buildRequestBody_TextOnlyStripsImages(t *testing.T) {
	exec := NewCommandCodeExecutor(&config.Config{})
	// deepseek/deepseek-v4-pro is text-only in the 1.96.1 catalog: the CLI
	// strips images (stripImages), marking images in the last image-bearing
	// user message and omitting images from earlier user messages.
	req := cliproxyexecutor.Request{
		Model:   "deepseek/deepseek-v4-pro",
		Payload: []byte(`{"model":"deepseek/deepseek-v4-pro","messages":[{"role":"user","content":[{"type":"image_url","image_url":{"url":"data:image/png;base64,QUFBQQ=="}}]},{"role":"user","content":[{"type":"text","text":"look"},{"type":"image_url","image_url":{"url":"data:image/png;base64,QkJCQg=="}}]}],"stream":true}`),
	}
	opts := cliproxyexecutor.Options{Stream: true, SourceFormat: sdktranslator.FromString("openai")}
	body := string(exec.buildRequestBody(req, opts, nil))
	if strings.Contains(body, `"type":"image"`) || strings.Contains(body, "QUFBQQ") || strings.Contains(body, "QkJCQg") {
		t.Errorf("text-only model body still carries image blocks:\n%s", body)
	}
	if !strings.Contains(body, "attached_image index=") {
		t.Errorf("missing vision marker for last user message:\n%s", body)
	}
	if !strings.Contains(body, "[image omitted: the active model is text-only]") {
		t.Errorf("missing omission placeholder for earlier user message:\n%s", body)
	}
	if !strings.Contains(body, `"text":"look"`) {
		t.Errorf("text block lost:\n%s", body)
	}
}

func TestCommandCodeExecutor_buildRequestBody_NoThinkingModelOmitsEffort(t *testing.T) {
	exec := NewCommandCodeExecutor(&config.Config{})
	// moonshotai/Kimi-K2.6 has null reasoningEfforts in the 1.96.1 catalog;
	// the CLI supportsThinking gate omits reasoning_effort entirely.
	for _, tc := range []struct{ name, model, payload string }{
		{"body effort", "moonshotai/Kimi-K2.6", `{"model":"moonshotai/Kimi-K2.6","messages":[{"role":"user","content":"hi"}],"reasoning_effort":"high","stream":true}`},
		{"suffix effort", "moonshotai/Kimi-K2.6(high)", `{"model":"moonshotai/Kimi-K2.6(high)","messages":[{"role":"user","content":"hi"}],"stream":true}`},
	} {
		req := cliproxyexecutor.Request{Model: tc.model, Payload: []byte(tc.payload)}
		opts := cliproxyexecutor.Options{Stream: true, SourceFormat: sdktranslator.FromString("openai")}
		body := string(exec.buildRequestBody(req, opts, nil))
		if strings.Contains(body, "reasoning_effort") {
			t.Errorf("%s: reasoning_effort leaked for no-thinking model:\n%s", tc.name, body)
		}
	}
}

func TestCommandCodeToolArguments(t *testing.T) {
	// command-code@1.96.1 coerceToolInput semantics for the tool-call event
	// input (input ?? args).
	tests := []struct{ name, line, want string }{
		{"object input", `{"type":"tool-call","input":{"path":"."}}`, `{"path":"."}`},
		{"json object string input", `{"type":"tool-call","input":"{\"a\":1}"}`, `{"a":1}`},
		{"plain string input coerces to empty", `{"type":"tool-call","input":"hello"}`, `{}`},
		{"single element array unwraps", `{"type":"tool-call","input":[{"a":1}]}`, `{"a":1}`},
		{"multi element array coerces to empty", `{"type":"tool-call","input":[{"a":1},{"b":2}]}`, `{}`},
		{"number input coerces to empty", `{"type":"tool-call","input":42}`, `{}`},
		{"null input falls back to args", `{"type":"tool-call","input":null,"args":{"b":2}}`, `{"b":2}`},
		{"args object", `{"type":"tool-call","args":{"b":2}}`, `{"b":2}`},
		{"missing input", `{"type":"tool-call"}`, `{}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := commandCodeToolArguments([]byte(tt.line)); got != tt.want {
				t.Errorf("commandCodeToolArguments = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestCommandCodeExecutor_aggregateStreamSegment_CacheWrite1h(t *testing.T) {
	exec := NewCommandCodeExecutor(&config.Config{})
	stream := `{"type":"provider-metadata","providerMetadata":{"anthropic":{"usage":{"cache_creation":{"ephemeral_1h_input_tokens":7}}}}}` + "\n" +
		`{"type":"text-delta","text":"hi"}` + "\n" +
		`{"type":"finish","finishReason":"end_turn","totalUsage":{"inputTokens":10,"outputTokens":5,"inputTokenDetails":{"cacheReadTokens":4,"cacheWriteTokens":2}}}` + "\n"
	seg, err := exec.aggregateStreamSegment(context.Background(), strings.NewReader(stream))
	if err != nil {
		t.Fatalf("aggregateStreamSegment failed: %v", err)
	}
	if seg.detail.CacheCreation1hTokens == nil || *seg.detail.CacheCreation1hTokens != 7 {
		t.Errorf("CacheCreation1hTokens = %v, want 7", seg.detail.CacheCreation1hTokens)
	}
	if seg.detail.CacheCreationTokens != 2 {
		t.Errorf("CacheCreationTokens = %d, want 2", seg.detail.CacheCreationTokens)
	}
	if seg.pauseTurn {
		t.Error("pauseTurn = true, want false")
	}
}

func TestCommandCodeExecutor_ExecuteStream_PauseTurnContinuation(t *testing.T) {
	// command-code@1.96.1 createModelClient: a segment finishing with
	// rawFinishReason "pause_turn" is continued by re-posting the same
	// request; content and usage accumulate across segments.
	var mu sync.Mutex
	var bodies []string
	var requests atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/generate" {
			// Ignore the background fingerprint record fired by ExecuteStream.
			w.WriteHeader(http.StatusOK)
			return
		}
		bodyBytes, _ := io.ReadAll(r.Body)
		n := requests.Add(1)
		mu.Lock()
		bodies = append(bodies, string(bodyBytes))
		mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		if n == 1 {
			w.Write([]byte(`{"type":"text-delta","text":"Hello "}` + "\n"))
			w.Write([]byte(`{"type":"finish","rawFinishReason":"pause_turn","totalUsage":{"inputTokens":10,"outputTokens":5,"inputTokenDetails":{"cacheReadTokens":2}}}` + "\n"))
			return
		}
		w.Write([]byte(`{"type":"text-delta","text":"world"}` + "\n"))
		w.Write([]byte(`{"type":"finish","finishReason":"end_turn","totalUsage":{"inputTokens":3,"outputTokens":4,"inputTokenDetails":{"cacheReadTokens":1}}}` + "\n"))
	}))
	defer upstream.Close()

	exec := NewCommandCodeExecutor(&config.Config{})
	auth := &cliproxyauth.Auth{
		ID:         "test-auth",
		Provider:   "commandcode",
		Metadata:   map[string]any{"api_key": "test-key", "base_url": upstream.URL},
		Attributes: map[string]string{"base_url": upstream.URL},
	}
	req := cliproxyexecutor.Request{
		Model:   "deepseek/deepseek-v4-pro",
		Payload: []byte(`{"model":"deepseek/deepseek-v4-pro","messages":[{"role":"user","content":"hi"}],"stream":true}`),
	}
	opts := cliproxyexecutor.Options{Stream: true, SourceFormat: sdktranslator.FromString("openai"), OriginalRequest: req.Payload}

	result, err := exec.ExecuteStream(context.Background(), auth, req, opts)
	if err != nil {
		t.Fatalf("ExecuteStream failed: %v", err)
	}
	var chunks []string
	for ch := range result.Chunks {
		if ch.Err != nil {
			t.Fatalf("stream error: %v", ch.Err)
		}
		if ch.Payload != nil {
			chunks = append(chunks, string(ch.Payload))
		}
	}
	joined := strings.Join(chunks, "\n")
	if !strings.Contains(joined, `"content":"Hello "`) || !strings.Contains(joined, `"content":"world"`) {
		t.Errorf("missing text from either segment:\n%s", joined)
	}
	if got := strings.Count(joined, `"finish_reason":"stop"`); got != 1 {
		t.Errorf("finish chunks = %d, want exactly 1:\n%s", got, joined)
	}
	if !strings.Contains(joined, `"prompt_tokens":13`) || !strings.Contains(joined, `"completion_tokens":9`) {
		t.Errorf("usage not accumulated across segments:\n%s", joined)
	}
	if got := requests.Load(); got != 2 {
		t.Errorf("upstream requests = %d, want 2", got)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(bodies) != 2 || bodies[0] != bodies[1] {
		t.Errorf("continuation did not re-post the identical body: %q", bodies)
	}
}

func TestCommandCodeExecutor_Execute_PauseTurnContinuation(t *testing.T) {
	var requests atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/generate" {
			// Ignore the background fingerprint record fired by ExecuteStream.
			w.WriteHeader(http.StatusOK)
			return
		}
		n := requests.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		if n == 1 {
			w.Write([]byte(`{"type":"text-delta","text":"Hello "}` + "\n"))
			w.Write([]byte(`{"type":"finish","rawFinishReason":"pause_turn","totalUsage":{"inputTokens":10,"outputTokens":5}}}` + "\n"))
			return
		}
		w.Write([]byte(`{"type":"text-delta","text":"world"}` + "\n"))
		w.Write([]byte(`{"type":"finish","finishReason":"end_turn","totalUsage":{"inputTokens":3,"outputTokens":4}}}` + "\n"))
	}))
	defer upstream.Close()

	exec := NewCommandCodeExecutor(&config.Config{})
	auth := &cliproxyauth.Auth{
		ID:         "test-auth",
		Provider:   "commandcode",
		Metadata:   map[string]any{"api_key": "test-key", "base_url": upstream.URL},
		Attributes: map[string]string{"base_url": upstream.URL},
	}
	req := cliproxyexecutor.Request{
		Model:   "deepseek/deepseek-v4-pro",
		Payload: []byte(`{"model":"deepseek/deepseek-v4-pro","messages":[{"role":"user","content":"hi"}],"stream":true}`),
	}
	opts := cliproxyexecutor.Options{SourceFormat: sdktranslator.FromString("openai"), OriginalRequest: req.Payload}

	resp, err := exec.Execute(context.Background(), auth, req, opts)
	if err != nil {
		t.Fatalf("Execute failed: %v", err)
	}
	out := string(resp.Payload)
	if !strings.Contains(out, "Hello world") {
		t.Errorf("merged content missing:\n%s", out)
	}
	if !strings.Contains(out, `"finish_reason":"stop"`) {
		t.Errorf("missing stop finish reason:\n%s", out)
	}
	if got := requests.Load(); got != 2 {
		t.Errorf("upstream requests = %d, want 2", got)
	}
}

func TestCommandCodeExecutor_ExecuteStream_PauseTurnExhaustion(t *testing.T) {
	// The continuation budget is ccMaxPauseContinuations (ms=5 in
	// command-code@1.96.1): an always-pausing upstream is re-posted that many
	// times, then the turn completes with the last segment.
	var requests atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/generate" {
			// Ignore the background fingerprint record fired by ExecuteStream.
			w.WriteHeader(http.StatusOK)
			return
		}
		requests.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		w.Write([]byte(`{"type":"text-delta","text":"x"}` + "\n"))
		w.Write([]byte(`{"type":"finish","rawFinishReason":"pause_turn","totalUsage":{"inputTokens":1,"outputTokens":1}}}` + "\n"))
	}))
	defer upstream.Close()

	exec := NewCommandCodeExecutor(&config.Config{})
	auth := &cliproxyauth.Auth{
		ID:         "test-auth",
		Provider:   "commandcode",
		Metadata:   map[string]any{"api_key": "test-key", "base_url": upstream.URL},
		Attributes: map[string]string{"base_url": upstream.URL},
	}
	req := cliproxyexecutor.Request{
		Model:   "deepseek/deepseek-v4-pro",
		Payload: []byte(`{"model":"deepseek/deepseek-v4-pro","messages":[{"role":"user","content":"hi"}],"stream":true}`),
	}
	opts := cliproxyexecutor.Options{Stream: true, SourceFormat: sdktranslator.FromString("openai"), OriginalRequest: req.Payload}

	result, err := exec.ExecuteStream(context.Background(), auth, req, opts)
	if err != nil {
		t.Fatalf("ExecuteStream failed: %v", err)
	}
	var chunks []string
	for ch := range result.Chunks {
		if ch.Err != nil {
			t.Fatalf("stream error: %v", ch.Err)
		}
		if ch.Payload != nil {
			chunks = append(chunks, string(ch.Payload))
		}
	}
	joined := strings.Join(chunks, "\n")
	if got := strings.Count(joined, `"finish_reason":"stop"`); got != 1 {
		t.Errorf("finish chunks = %d, want exactly 1:\n%s", got, joined)
	}
	if got, want := requests.Load(), int32(1+ccMaxPauseContinuations); got != want {
		t.Errorf("upstream requests = %d, want %d", got, want)
	}
}
