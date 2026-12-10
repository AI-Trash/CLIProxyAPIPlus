package executor

import (
	"bufio"
	"bytes"
	"compress/flate"
	"compress/gzip"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/MoeForge/moego/ojson"
	"github.com/andybalholm/brotli"
	"github.com/google/uuid"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/registry"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/runtime/executor/helps"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/thinking"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/util"
	cliproxyauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
	cliproxyexecutor "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/executor"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/usage"
	sdktranslator "github.com/router-for-me/CLIProxyAPI/v8/sdk/translator"
	log "github.com/sirupsen/logrus"
)

const (
	commandCodeDefaultBaseURL = "https://api.commandcode.ai"
	ccHeaderProdEnv           = "production"
	ccDefaultProjectSlug      = "workspace"
	ccUserAgent               = "cli"
	// ccDefaultMaxTokens mirrors HT=64e3 in command-code@1.96.1: the
	// createModelClient maxOutputTokens fallback used when the caller does not
	// request a limit.
	ccDefaultMaxTokens = 64000
	// ccMaxOutputTokens is the hard ceiling the /v1/generate schema enforces
	// on params.max_tokens. The upstream rejects larger values with
	// 400 BAD_REQUEST: 'Too big: expected number to be <=200000 at
	// "params.max_tokens"', so every request must be clamped before it is sent.
	ccMaxOutputTokens = 200000
	// ccMaxPauseContinuations mirrors ms=5 in command-code@1.96.1: when a
	// /v1/generate segment finishes with rawFinishReason "pause_turn"
	// (server-side tool executed, turn paused), the CLI re-posts the same
	// request up to 5 more times and accumulates content/usage across
	// segments before returning the completed turn.
	ccMaxPauseContinuations = 5
)

// CommandCodeExecutor implements ProviderExecutor for the Command Code CLI's
// /v1/generate endpoint. This is the private protocol used by the command-code
// CLI itself — distinct from the provider API (/provider/v1/*) which may be
// restricted for certain subscription tiers.
type CommandCodeExecutor struct {
	cfg *config.Config
}

func NewCommandCodeExecutor(cfg *config.Config) *CommandCodeExecutor {
	return &CommandCodeExecutor{cfg: cfg}
}

func (e *CommandCodeExecutor) Identifier() string { return "commandcode" }

// HttpRequest injects credentials into an HTTP request.
func (e *CommandCodeExecutor) HttpRequest(ctx context.Context, auth *cliproxyauth.Auth, req *http.Request) (*http.Response, error) {
	if req == nil {
		return nil, fmt.Errorf("commandcode: request is nil")
	}
	if ctx == nil {
		ctx = req.Context()
	}
	httpReq := req.WithContext(ctx)
	e.injectHeaders(httpReq, auth, false)
	httpClient := newUtlsHTTPClient(ctx, e.cfg, auth, 0)
	return httpClient.Do(httpReq)
}

func (e *CommandCodeExecutor) injectHeaders(req *http.Request, auth *cliproxyauth.Auth, stream bool) {
	apiKey := e.resolveAPIKey(auth)
	if apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+apiKey)
	}

	// undici (Node's fetch) auto-adds these lowercase default headers to every
	// request. Go's transport does not send them, so add them explicitly.
	// Under HTTP/2 (used by the uTLS transport), all headers are sent lowercase
	// automatically, but we set them lowercase here for HTTP/1.1 fallback too.
	ccSetLowerHeader(req, "accept", "*/*")
	ccSetLowerHeader(req, "accept-language", "*")

	// Accept-Encoding: streams must use "identity" because the line scanner
	// cannot parse compressed bytes. Non-stream requests send the same value
	// as undici's default to match the CLI fingerprint.
	if stream {
		ccSetLowerHeader(req, "accept-encoding", "identity")
	} else {
		ccSetLowerHeader(req, "accept-encoding", "gzip, deflate, br")
	}

	// CLI fingerprint headers — the official CLI sets these in lowercase.
	// Verified against command-code@1.96.1 buildCommandAuthHeaders / buildCommandApiHeaders.
	// Header set: x-cli-environment, x-command-code-version, optional x-cli-surface,
	// x-session-id, x-project-slug, x-taste-learning, optional x-oss-primary-provider /
	// x-cmd-zdr, traceparent, User-Agent:cli.
	// NOTE: INTERNAL_TEAM_FLAG_HEADER ("x-co-flag") was removed from the CLI in
	// 1.44.0 and x-cmd-provider-deepseek-internal was dropped in 1.91.1 —
	// emitting either is a fingerprint mismatch.
	ccSetLowerHeader(req, "x-cli-environment", ccHeaderProdEnv)
	ccSetLowerHeader(req, "x-command-code-version", helps.CCCLIVersion)
	// CLI_SURFACE: the official CLI sets a surface only for its alternate
	// front-ends (setCliSurface("acp") in `cmd acp`, setCliSurface("rpc") in
	// `cmd rpc`); the regular interactive/print chat path never calls
	// setCliSurface, so the header is absent there. We therefore omit it by
	// default and only send it when a credential explicitly requests a surface,
	// because a surface value the client did not actually start is a
	// fingerprint mismatch.
	if surface := e.resolveString(auth, "cli_surface", ""); surface != "" {
		ccSetLowerHeader(req, "x-cli-surface", surface)
	}
	// Stable session id per apiKey (CLI reuses one session for the process).
	// Override via auth attributes/metadata "session_id" when needed.
	// Official CLI: addGenerateSessionHeader uses body.threadId or randomUUID;
	// main chat path always supplies e.sessionId so we mirror a stable id.
	sessionID := e.resolveString(auth, "session_id", "")
	if sessionID == "" {
		sessionID = helps.CCSessionIDFor(apiKey)
	}
	ccSetLowerHeader(req, "x-session-id", sessionID)
	// Official CLI: x-project-slug = getCurrentProjectDirName() (cwd slug).
	// Prefer auth override, else the seeded session project name so header and
	// body config stay coherent for the same apiKey.
	projectSlug := e.resolveString(auth, "project_slug", "")
	if projectSlug == "" {
		if sc := helps.CCSessionContextFor(apiKey); sc != nil && sc.ProjectSlug != "" {
			projectSlug = sc.ProjectSlug
		}
	}
	if projectSlug == "" {
		projectSlug = ccDefaultProjectSlug
	}
	ccSetLowerHeader(req, "x-project-slug", projectSlug)
	ccSetLowerHeader(req, "x-taste-learning", e.resolveString(auth, "taste_learning", "true"))
	// OSS_PRIMARY_PROVIDER: set when process.env.OSS_PRIMARY_PROVIDER is set.
	// Conditional in the official CLI, so optional here (defaults to not sent).
	if ossProv := e.resolveString(auth, "oss_primary_provider", ""); ossProv != "" {
		ccSetLowerHeader(req, "x-oss-primary-provider", ossProv)
	}
	// CMD_ZDR: official CLI sends x-cmd-zdr: "1" only when process.env.CMD_ZDR==="1".
	if zdr := e.resolveString(auth, "cmd_zdr", ""); zdr == "1" {
		ccSetLowerHeader(req, "x-cmd-zdr", "1")
	}
	if tp := ccGenerateTraceparent(); tp != "" {
		ccSetLowerHeader(req, "traceparent", tp)
	}

	// The official command-code CLI (>=0.40.x) explicitly attaches
	// "User-Agent: cli" to every request via Node's fetch (undici).
	// Go's transport would otherwise emit "Go-http-client/1.1" which is a
	// strong proxy signal. We must send the literal "cli" string.
	ccSetLowerHeader(req, "User-Agent", ccUserAgent)

	if auth != nil && auth.Metadata != nil {
		if tok, ok := auth.Metadata["oauth_token"].(string); ok && tok != "" {
			ccSetLowerHeader(req, "x-oauth-token", "Bearer "+tok)
		}
		if prov, ok := auth.Metadata["oauth_provider"].(string); ok && prov != "" {
			ccSetLowerHeader(req, "x-oauth-provider", prov)
		}
	}
	if auth != nil {
		util.ApplyCustomHeadersFromAttrs(req, auth.Attributes)
	}
}

// ccSetLowerHeader sets a header using exact (lowercase) key casing, bypassing
// Go's automatic canonicalization to Title-Case. This is necessary because the
// command-code CLI sends headers in lowercase (via Node's fetch/undici), and
// the difference is detectable over HTTP/1.1.
func ccSetLowerHeader(req *http.Request, key, value string) {
	// Delete any canonicalized variant first to avoid duplicate keys.
	req.Header.Del(key)
	req.Header[key] = []string{value}
}

func (e *CommandCodeExecutor) resolveAPIKey(auth *cliproxyauth.Auth) string {
	if auth == nil {
		return ""
	}
	if auth.Attributes != nil {
		if k := strings.TrimSpace(auth.Attributes["api_key"]); k != "" {
			return k
		}
	}
	if auth.Metadata != nil {
		if k, ok := auth.Metadata["api_key"].(string); ok {
			return strings.TrimSpace(k)
		}
	}
	return ""
}

func (e *CommandCodeExecutor) resolveBaseURL(auth *cliproxyauth.Auth) string {
	if auth != nil {
		if auth.Attributes != nil {
			if u := strings.TrimSpace(auth.Attributes["base_url"]); u != "" {
				return u
			}
		}
		if auth.Metadata != nil {
			if u, ok := auth.Metadata["base_url"].(string); ok {
				return strings.TrimSpace(u)
			}
		}
	}
	return commandCodeDefaultBaseURL
}

// resolveString resolves a string value from auth attributes/metadata with a
// fallback default. Attributes take priority over metadata.
func (e *CommandCodeExecutor) resolveString(auth *cliproxyauth.Auth, key, fallback string) string {
	if auth != nil {
		if auth.Attributes != nil {
			if v := strings.TrimSpace(auth.Attributes[key]); v != "" {
				return v
			}
		}
		if auth.Metadata != nil {
			if v, ok := auth.Metadata[key].(string); ok {
				if v = strings.TrimSpace(v); v != "" {
					return v
				}
			}
		}
	}
	return fallback
}

// ccGenerateTraceparent generates a valid W3C Trace Context "traceparent"
// header value (00-<32hex traceId>-<16hex spanId>-01) that the official CLI's
// OpenTelemetry instrumentation attaches to every request.
func ccGenerateTraceparent() string {
	var traceBuf [16]byte
	var spanBuf [8]byte
	if _, err := rand.Read(traceBuf[:]); err != nil {
		return ""
	}
	if _, err := rand.Read(spanBuf[:]); err != nil {
		return ""
	}
	// traceId and spanId must not be all-zero per W3C spec.
	allZero := func(b []byte) bool {
		for _, v := range b {
			if v != 0 {
				return false
			}
		}
		return true
	}
	if allZero(traceBuf[:]) || allZero(spanBuf[:]) {
		return ""
	}
	return fmt.Sprintf("00-%s-%s-01", hex.EncodeToString(traceBuf[:]), hex.EncodeToString(spanBuf[:]))
}

// Execute performs a non-streaming request via /v1/generate.
//
// The command-code API endpoint (/v1/generate) is a server-side streaming
// endpoint. The official CLI always sends "stream":true and consumes the
// line-delimited JSON event stream. Sending "stream":false is detected as a
// proxy signal and rejected with "Proxy use detected. This endpoint only
// serves CLI." Therefore even when the caller wants a non-streaming response
// we must open a streaming request, accumulate events internally, and only
// then translate the assembled message into the requested format.
func (e *CommandCodeExecutor) Execute(ctx context.Context, auth *cliproxyauth.Auth, req cliproxyexecutor.Request, opts cliproxyexecutor.Options) (resp cliproxyexecutor.Response, err error) {
	baseModel := thinking.ParseSuffix(req.Model).ModelName
	reporter := newUsageReporter(ctx, e.Identifier(), baseModel, auth)
	defer reporter.trackFailure(ctx, &err)

	baseURL := e.resolveBaseURL(auth)
	apiKey := e.resolveAPIKey(auth)
	if apiKey == "" {
		err = statusErr{code: http.StatusUnauthorized, msg: "missing command-code api key"}
		return
	}

	// Best-effort: register a device fingerprint the first time we see this
	// (baseURL, apiKey) pair. Runs in the background so chat latency is not
	// affected, and matches the official CLI's startup behavior.
	helps.RecordFingerprintIfNeeded(baseURL, apiKey)

	// Always stream upstream — see function comment. We aggregate below.
	ccBody := e.buildRequestBody(req, opts, auth)

	httpReq, err := e.buildHTTPRequest(ctx, baseURL, "/v1/generate", apiKey, ccBody, auth, true)
	if err != nil {
		return resp, err
	}

	httpClient := newUtlsHTTPClient(ctx, e.cfg, auth, 0)
	httpResp, err := httpClient.Do(httpReq)
	if err != nil {
		recordAPIResponseError(ctx, e.cfg, err)
		return resp, err
	}
	recordAPIResponseMetadata(ctx, e.cfg, httpResp.StatusCode, httpResp.Header.Clone())

	if httpResp.StatusCode < 200 || httpResp.StatusCode >= 300 {
		b, _ := io.ReadAll(httpResp.Body)
		_ = httpResp.Body.Close()
		appendAPIResponseChunk(ctx, e.cfg, b)
		log.Debugf("commandcode: error status=%d body=%s", httpResp.StatusCode, summarizeErrorBody(httpResp.Header.Get("Content-Type"), b))
		err = statusErr{code: httpResp.StatusCode, msg: string(b)}
		return
	}

	// Aggregate the segment stream. A segment that finishes with
	// rawFinishReason "pause_turn" is continued by re-posting the same
	// request (up to ccMaxPauseContinuations times), mirroring the CLI's
	// createModelClient loop; content and usage accumulate across segments.
	var (
		mergedText      strings.Builder
		mergedReasoning strings.Builder
		mergedToolCalls []map[string]any
		detail          usage.Detail
		cacheWrite1h    *int64
		finishReason    string
		segmentBody     io.ReadCloser = httpResp.Body
	)
	for segment := 0; ; segment++ {
		seg, errAgg := e.aggregateStreamSegment(ctx, segmentBody)
		_ = segmentBody.Close()
		if errAgg != nil {
			if errors.Is(errAgg, errStreamAborted) {
				reporter.publishFailure(ctx)
			}
			recordAPIResponseError(ctx, e.cfg, errAgg)
			err = errAgg
			return
		}
		mergedText.WriteString(seg.text)
		mergedReasoning.WriteString(seg.reasoning)
		mergedToolCalls = append(mergedToolCalls, seg.toolCalls...)
		detail.InputTokens += seg.detail.InputTokens
		detail.OutputTokens += seg.detail.OutputTokens
		detail.CachedTokens += seg.detail.CachedTokens
		detail.CacheCreationTokens += seg.detail.CacheCreationTokens
		detail.TotalTokens += seg.detail.TotalTokens
		if seg.detail.CacheCreation1hTokens != nil {
			cacheWrite1h = commandCodeAddCacheWrite1h(cacheWrite1h, *seg.detail.CacheCreation1hTokens, true)
		}
		finishReason = seg.finishReason
		if !seg.pauseTurn || segment >= ccMaxPauseContinuations {
			break
		}
		log.Debugf("commandcode: pause_turn continuation segment=%d", segment+1)
		nextReq, errReq := e.buildHTTPRequest(ctx, baseURL, "/v1/generate", apiKey, ccBody, auth, true)
		if errReq != nil {
			err = errReq
			return
		}
		nextResp, errDo := httpClient.Do(nextReq)
		if errDo != nil {
			recordAPIResponseError(ctx, e.cfg, errDo)
			err = errDo
			return
		}
		recordAPIResponseMetadata(ctx, e.cfg, nextResp.StatusCode, nextResp.Header.Clone())
		if nextResp.StatusCode < 200 || nextResp.StatusCode >= 300 {
			b, _ := io.ReadAll(nextResp.Body)
			_ = nextResp.Body.Close()
			appendAPIResponseChunk(ctx, e.cfg, b)
			log.Debugf("commandcode: continuation error status=%d body=%s", nextResp.StatusCode, summarizeErrorBody(nextResp.Header.Get("Content-Type"), b))
			err = statusErr{code: nextResp.StatusCode, msg: string(b)}
			return
		}
		segmentBody = nextResp.Body
	}
	detail.CacheCreation1hTokens = cacheWrite1h
	if detail.InputTokens+detail.OutputTokens > 0 {
		detail.TotalTokens = detail.InputTokens + detail.OutputTokens
	}
	openAIResp, errMarshal := buildCCAggregatedOpenAIJSON(mergedText.String(), mergedReasoning.String(), mergedToolCalls, detail, finishReason)
	if errMarshal != nil {
		err = errMarshal
		return
	}
	if detail.TotalTokens > 0 || detail.InputTokens > 0 || detail.OutputTokens > 0 {
		reporter.publish(ctx, detail)
	}
	reporter.ensurePublished(ctx)

	_ = finishReason // finishReason is reflected inside openAIResp via TranslateNonStream

	from := opts.SourceFormat
	responseFormat := cliproxyexecutor.ResponseFormatOrSource(opts)
	to := sdktranslator.FromString("openai")
	translated := sdktranslator.TranslateRequest(from, to, baseModel, req.Payload, false)
	var param any
	out := sdktranslator.TranslateNonStream(ctx, to, responseFormat, req.Model, opts.OriginalRequest, translated, openAIResp, &param)
	return cliproxyexecutor.Response{Payload: out, Headers: httpResp.Header.Clone()}, nil
}

// ExecuteStream performs a streaming request via /v1/generate.
// The response is line-delimited JSON (NOT standard SSE with "data:" prefix).
// Each line is a JSON object like {"type":"text-delta","text":"hello"}.
//
// Output format depends on the request endpoint:
//   - /v1/chat/completions (SourceFormat="openai"): outputs OpenAI SSE chunks
//   - /v1/responses (SourceFormat="openai-response"): outputs Codex response format
func (e *CommandCodeExecutor) ExecuteStream(ctx context.Context, auth *cliproxyauth.Auth, req cliproxyexecutor.Request, opts cliproxyexecutor.Options) (_ *cliproxyexecutor.StreamResult, err error) {
	baseModel := thinking.ParseSuffix(req.Model).ModelName
	reporter := newUsageReporter(ctx, e.Identifier(), baseModel, auth)
	defer reporter.trackFailure(ctx, &err)

	baseURL := e.resolveBaseURL(auth)
	apiKey := e.resolveAPIKey(auth)
	if apiKey == "" {
		err = statusErr{code: http.StatusUnauthorized, msg: "missing command-code api key"}
		return nil, err
	}

	// Best-effort: register a device fingerprint the first time we see this
	// (baseURL, apiKey) pair. Runs in the background so chat latency is not
	// affected, and matches the official CLI's startup behavior.
	helps.RecordFingerprintIfNeeded(baseURL, apiKey)

	// Always stream upstream — /v1/generate is streaming-only.
	ccBody := e.buildRequestBody(req, opts, auth)

	httpReq, err := e.buildHTTPRequest(ctx, baseURL, "/v1/generate", apiKey, ccBody, auth, true)
	if err != nil {
		return nil, err
	}

	httpClient := newUtlsHTTPClient(ctx, e.cfg, auth, 0)
	httpResp, err := httpClient.Do(httpReq)
	if err != nil {
		recordAPIResponseError(ctx, e.cfg, err)
		return nil, err
	}
	recordAPIResponseMetadata(ctx, e.cfg, httpResp.StatusCode, httpResp.Header.Clone())

	if httpResp.StatusCode < 200 || httpResp.StatusCode >= 300 {
		b, _ := io.ReadAll(httpResp.Body)
		appendAPIResponseChunk(ctx, e.cfg, b)
		log.Debugf("commandcode: stream error status=%d body=%s", httpResp.StatusCode, summarizeErrorBody(httpResp.Header.Get("Content-Type"), b))
		httpResp.Body.Close()
		err = statusErr{code: httpResp.StatusCode, msg: string(b)}
		return nil, err
	}

	out := make(chan cliproxyexecutor.StreamChunk)
	go func() {
		defer close(out)

		to := sdktranslator.FromString("openai")
		responseFormat := cliproxyexecutor.ResponseFormatOrSource(opts)
		translated := sdktranslator.TranslateRequest(opts.SourceFormat, to, baseModel, req.Payload, true)
		var param any

		// promptTokens/completionTokens/cachedTokens/cacheWriteTokens are
		// cumulative totals across pause_turn segments (the CLI accumulates
		// segment usage with addUsage3 in createModelClient).
		var (
			finished         bool
			doneSent         bool
			anyUsage         bool
			sawToolCall      bool
			accText          strings.Builder
			promptTokens     int64
			completionTokens int64
			cachedTokens     int64
			cacheWriteTokens int64
			cacheWrite1h     *int64
			chunkCount       int
			textChunkCount   int
			toolCallCount    int
		)

		log.Infof("[commandcode] ExecuteStream start model=%s sourceFormat=%s", req.Model, opts.SourceFormat)

		segmentBody := httpResp.Body
		defer func() { _ = segmentBody.Close() }()
		for segment := 0; ; segment++ {
			scanner := bufio.NewScanner(segmentBody)
			scanner.Buffer(nil, 52_428_800)

			var (
				segUsageSeen        bool
				segPaused           bool
				segCapturedCacheWs  int64
				segCacheWrite1h     int64
				segCacheWrite1hSeen bool
			)

			for scanner.Scan() {
				chunkCount++
				line := bytes.TrimSpace(scanner.Bytes())
				appendAPIResponseChunk(ctx, e.cfg, line)
				if len(line) == 0 {
					continue
				}

				if bytes.HasPrefix(line, []byte("data:")) {
					line = bytes.TrimSpace(line[5:])
				}

				chunkType := ojson.GetBytes(line, "type").String()

				switch {
				case chunkType == "text-delta":
					textChunkCount++
					text := ojson.GetBytes(line, "text").String()
					if text == "" {
						continue
					}
					accText.WriteString(text)

					// Build OpenAI SSE chunk, then translate to source format
					chunk := buildCCChunk(text)
					emitCommandCodeTranslatedStreamChunk(ctx, out, to, responseFormat, req.Model, opts.OriginalRequest, translated, chunk, &param)

				case chunkType == "reasoning-delta":
					// command-code@1.96.1 consumeStream handles reasoning-start /
					// reasoning-delta / reasoning-end plus provider-metadata.
					// Forward deltas as OpenAI reasoning_content so clients that
					// surface thinking see it.
					text := ojson.GetBytes(line, "text").String()
					if text == "" {
						continue
					}
					chunk := buildCCReasoningChunk(text)
					emitCommandCodeTranslatedStreamChunk(ctx, out, to, responseFormat, req.Model, opts.OriginalRequest, translated, chunk, &param)

				case chunkType == "reasoning-start", chunkType == "reasoning-end", chunkType == "text-start":
					// Lifecycle markers — no payload to forward.

				case chunkType == "tool-input-start", chunkType == "tool-input-delta", chunkType == "file", chunkType == "source":
					// 1.96.1 isFirstTokenEvent also treats these as first-token
					// markers. consumeStream does not accumulate them; skip.

				case chunkType == "tool-call":
					id := ojson.GetBytes(line, "toolCallId").String()
					if id == "" {
						id = ojson.GetBytes(line, "id").String()
					}
					if id == "" {
						id = "call_" + strings.ReplaceAll(uuid.New().String(), "-", "")
					}
					name := ojson.GetBytes(line, "toolName").String()
					if name == "" {
						name = ojson.GetBytes(line, "name").String()
					}
					if name == "" {
						log.Debugf("commandcode: skipping tool-call with empty name")
						continue
					}

					sawToolCall = true
					toolIndex := toolCallCount
					toolCallCount++
					arguments := commandCodeToolArguments(line)
					chunk := buildCCToolCallChunk(toolIndex, id, name, arguments)
					emitCommandCodeTranslatedStreamChunk(ctx, out, to, responseFormat, req.Model, opts.OriginalRequest, translated, chunk, &param)

				case chunkType == "finish":
					usageNode := ojson.GetBytes(line, "totalUsage")
					var segCacheWrite int64
					if cacheWrite := usageNode.Get("inputTokenDetails.cacheWriteTokens"); cacheWrite.Exists() && cacheWrite.Int() > 0 {
						segCacheWrite = cacheWrite.Int()
					}
					// 1.96.1: the separately captured cache-write count only
					// applies when this segment finish event reported none.
					if segCacheWrite == 0 && segCapturedCacheWs > 0 {
						segCacheWrite = segCapturedCacheWs
					}
					segPaused = commandCodeIsPauseTurn(line)
					if !segUsageSeen {
						segUsageSeen = true
						promptTokens += usageNode.Get("inputTokens").Int()
						completionTokens += usageNode.Get("outputTokens").Int()
						// command-code@1.96.1 finish event: totalUsage.inputTokenDetails
						// carries cacheReadTokens / cacheWriteTokens.
						if cached := usageNode.Get("inputTokenDetails.cacheReadTokens"); cached.Exists() {
							cachedTokens += cached.Int()
						}
						cacheWriteTokens += segCacheWrite
						if segCacheWrite1hSeen {
							cacheWrite1h = commandCodeAddCacheWrite1h(cacheWrite1h, segCacheWrite1h, true)
						}
						if usageNode.Exists() {
							anyUsage = true
						}
					}
					if segPaused && segment < ccMaxPauseContinuations {
						// Paused turn: emit no finish/[DONE] and publish nothing
						// yet. The segment loop re-posts the same request and
						// content/usage keep accumulating, mirroring the CLI.
						continue
					}
					finished = true
					if anyUsage {
						detail := usage.Detail{
							InputTokens:           promptTokens,
							OutputTokens:          completionTokens,
							CachedTokens:          cachedTokens,
							CacheCreationTokens:   cacheWriteTokens,
							CacheCreation1hTokens: cacheWrite1h,
						}
						detail.TotalTokens = promptTokens + completionTokens
						if detail.TotalTokens == 0 && usageNode.Exists() {
							detail.TotalTokens = usageNode.Get("totalTokens").Int()
						}
						reporter.publish(ctx, detail)
					}
					// command-code@1.96.1: a refusal in either finishReason or
					// rawFinishReason wins over the other mapping.
					finishReason := commandCodeEventFinishReason(line, sawToolCall)
					chunk := buildCCFinishChunk(promptTokens, completionTokens, cachedTokens, finishReason)
					emitCommandCodeTranslatedStreamChunk(ctx, out, to, responseFormat, req.Model, opts.OriginalRequest, translated, chunk, &param)
					emitCommandCodeTranslatedStreamChunk(ctx, out, to, responseFormat, req.Model, opts.OriginalRequest, translated, []byte("data: [DONE]"), &param)
					doneSent = true

				case chunkType == "tool-result":
					// Server-executed tool result (e.g. from built-in web_fetch or tool_search).
					// Command Code CLI tracks this internally as server_tool_result.
					// In proxy stream, we consume it cleanly without erroring.
					continue

				case chunkType == "provider-metadata":
					// readCacheWriteTokens1h: Anthropic 1h-cache write tokens.
					// consumeStream keeps the last value reported in this segment
					// and merges it into usage. Never an error/completion signal.
					if tokens, ok := commandCodeCacheWrite1h(line); ok {
						segCacheWrite1h = tokens
						segCacheWrite1hSeen = true
					}
					continue

				case chunkType == "cache-write-tokens":
					// consumeStream reads cacheWriteTokens from this event
					// (readCapturedCacheWriteTokens) and only applies it at the end
					// when the finish usage reported none.
					if captured := commandCodeCacheWriteTokens(line); captured > 0 {
						segCapturedCacheWs = captured
					}
					continue

				case chunkType == "error":
					msg := parseCommandCodeStreamErrorMessage(line)
					log.Debugf("commandcode: stream error msg=%s", msg)
					reporter.publishFailure(ctx)
					out <- cliproxyexecutor.StreamChunk{Err: fmt.Errorf("%s", msg)}

				case chunkType == "abort":
					reporter.publishFailure(ctx)
					out <- cliproxyexecutor.StreamChunk{Err: fmt.Errorf("aborted")}
					return

				default:
					// reasoning/tool events — skip
				}
			}

			if scanErr := scanner.Err(); scanErr != nil {
				log.Errorf("[commandcode] scanner error: %v", scanErr)
				recordAPIResponseError(ctx, e.cfg, scanErr)
				reporter.publishFailure(ctx)
				out <- cliproxyexecutor.StreamChunk{Err: scanErr}
				return
			}
			_ = segmentBody.Close()
			if segPaused && segment < ccMaxPauseContinuations {
				log.Debugf("[commandcode] pause_turn continuation segment=%d", segment+1)
				nextReq, errReq := e.buildHTTPRequest(ctx, baseURL, "/v1/generate", apiKey, ccBody, auth, true)
				if errReq != nil {
					reporter.publishFailure(ctx)
					out <- cliproxyexecutor.StreamChunk{Err: errReq}
					return
				}
				nextResp, errDo := httpClient.Do(nextReq)
				if errDo != nil {
					recordAPIResponseError(ctx, e.cfg, errDo)
					reporter.publishFailure(ctx)
					out <- cliproxyexecutor.StreamChunk{Err: errDo}
					return
				}
				recordAPIResponseMetadata(ctx, e.cfg, nextResp.StatusCode, nextResp.Header.Clone())
				if nextResp.StatusCode < 200 || nextResp.StatusCode >= 300 {
					b, _ := io.ReadAll(nextResp.Body)
					_ = nextResp.Body.Close()
					appendAPIResponseChunk(ctx, e.cfg, b)
					log.Debugf("commandcode: stream continuation error status=%d body=%s", nextResp.StatusCode, summarizeErrorBody(nextResp.Header.Get("Content-Type"), b))
					reporter.publishFailure(ctx)
					out <- cliproxyexecutor.StreamChunk{Err: statusErr{code: nextResp.StatusCode, msg: string(b)}}
					return
				}
				segmentBody = nextResp.Body
				continue
			}
			if !finished {
				log.Warnf("[commandcode] stream ended without finish event: chunkCount=%d", chunkCount)
				emitCommandCodeTranslatedStreamChunk(ctx, out, to, responseFormat, req.Model, opts.OriginalRequest, translated, buildCCFinishChunk(promptTokens, completionTokens, cachedTokens, mapCommandCodeFinishReason("", sawToolCall)), &param)
				emitCommandCodeTranslatedStreamChunk(ctx, out, to, responseFormat, req.Model, opts.OriginalRequest, translated, []byte("data: [DONE]"), &param)
				doneSent = true
			} else {
				log.Infof("[commandcode] stream completed: chunkCount=%d textChunkCount=%d toolCallCount=%d textLen=%d promptTokens=%d completionTokens=%d",
					chunkCount, textChunkCount, toolCallCount, accText.Len(), promptTokens, completionTokens)
			}
			if finished && !doneSent {
				emitCommandCodeTranslatedStreamChunk(ctx, out, to, responseFormat, req.Model, opts.OriginalRequest, translated, []byte("data: [DONE]"), &param)
			}
			break
		}
		reporter.ensurePublished(ctx)
	}()

	return &cliproxyexecutor.StreamResult{Headers: httpResp.Header.Clone(), Chunks: out}, nil
}

func (e *CommandCodeExecutor) CountTokens(ctx context.Context, auth *cliproxyauth.Auth, req cliproxyexecutor.Request, opts cliproxyexecutor.Options) (cliproxyexecutor.Response, error) {
	baseModel := thinking.ParseSuffix(req.Model).ModelName
	from := opts.SourceFormat
	to := sdktranslator.FromString("openai")
	translated := sdktranslator.TranslateRequest(from, to, baseModel, req.Payload, false)

	translated, err := thinking.ApplyThinking(translated, req.Model, from.String(), to.String(), e.Identifier())
	if err != nil {
		return cliproxyexecutor.Response{}, err
	}

	enc, err := tokenizerForModel(baseModel)
	if err != nil {
		return cliproxyexecutor.Response{}, fmt.Errorf("commandcode: tokenizer init failed: %w", err)
	}
	count, err := countOpenAIChatTokens(enc, translated)
	if err != nil {
		return cliproxyexecutor.Response{}, fmt.Errorf("commandcode: token counting failed: %w", err)
	}

	usageJSON := buildOpenAIUsageJSON(count)
	translatedUsage := sdktranslator.TranslateTokenCount(ctx, to, from, count, usageJSON)
	return cliproxyexecutor.Response{Payload: []byte(translatedUsage)}, nil
}

func (e *CommandCodeExecutor) Refresh(ctx context.Context, auth *cliproxyauth.Auth) (*cliproxyauth.Auth, error) {
	log.Debugf("commandcode: refresh (no-op)")
	return auth, nil
}

// --- internal helpers ---

func (e *CommandCodeExecutor) buildHTTPRequest(ctx context.Context, baseURL, endpoint, apiKey string, body []byte, auth *cliproxyauth.Auth, stream bool) (*http.Request, error) {
	url := strings.TrimSuffix(baseURL, "/") + endpoint
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	e.injectHeaders(httpReq, auth, stream)

	var authID, authLabel, authType, authValue string
	if auth != nil {
		authID = auth.ID
		authLabel = auth.Label
		authType, authValue = auth.AccountInfo()
	}
	recordAPIRequest(ctx, e.cfg, upstreamRequestLog{
		URL:       url,
		Method:    http.MethodPost,
		Headers:   httpReq.Header.Clone(),
		Body:      body,
		Provider:  e.Identifier(),
		AuthID:    authID,
		AuthLabel: authLabel,
		AuthType:  authType,
		AuthValue: authValue,
	})
	return httpReq, nil
}

func (e *CommandCodeExecutor) buildRequestBody(req cliproxyexecutor.Request, opts cliproxyexecutor.Options, auth *cliproxyauth.Auth) []byte {
	payload := req.Payload
	// Wire model IDs match command-code@1.96.1 catalog canonical form
	// (bare Claude/GPT ids, org/name for gateway models) — not billing
	// "provider:id" prefixes.
	model := canonicalizeCommandCodeModel(req.Model)

	// Use the proxy's built-in translator to convert from source format to
	// OpenAI format — this properly resolves content nesting.
	from := opts.SourceFormat
	to := sdktranslator.FromString("openai")
	translated := sdktranslator.TranslateRequest(from, to, model, payload, true)

	// Command-code expects: content as array-of-blocks, system in params.system
	messages, sysPrompt := convertMessagesForCC(translated)
	if messages == "" || messages == "[]" {
		if input := ojson.GetBytes(payload, "input"); input.Exists() {
			if input.Type == ojson.String {
				messages = fmt.Sprintf(`[{"role":"user","content":[{"type":"text","text":%s}]}]`, ccEncode(input.String()))
			} else if input.IsArray() {
				messages = fmt.Sprintf(`[{"role":"user","content":%s}]`, input.Raw)
			}
		}
	}
	if messages == "" {
		messages = "[]"
	}
	// stripImages: text-only catalog models receive text markers instead of
	// image blocks, mirroring createModelClient in the official CLI.
	messages = commandCodeStripImages(model, messages)

	maxTokens := ojson.GetBytes(translated, "max_tokens").Int()
	if maxTokens == 0 {
		maxTokens = ojson.GetBytes(translated, "max_completion_tokens").Int()
	}
	if maxTokens == 0 {
		// Official CLI default: HT=64e3 in command-code@1.96.1
		// (createModelClient maxOutputTokens fallback).
		maxTokens = ccDefaultMaxTokens
	}
	maxTokens = clampCommandCodeMaxTokens(model, maxTokens)

	// System prompt from translation takes priority; fall back to instructions
	if sysPrompt == "" {
		sysPrompt = ojson.GetBytes(translated, "system").String()
	}
	if sysPrompt == "" {
		sysPrompt = ojson.GetBytes(payload, "instructions").String()
	}
	// Params mirror command-code@1.96.1 createModelClient body.params: model,
	// messages, tools, system (or systemSections via toWireSystem for cache
	// control), max_tokens, stream (always true). Optional temperature /
	// reasoning_effort are added below when present.
	params := fmt.Sprintf(`"model":%s,"messages":%s,"tools":%s,"max_tokens":%d,"stream":true`,
		ccEncode(model), messages, convertToolsForCC(translated), maxTokens)
	// Body shape mirrors command-code@1.96.1 transport.postStream({route:cM,body}):
	// config + memory/taste/skills null + permissionMode + optional threadId
	// (UUID only) + params. mode, promptCache and subagent are omitted when unset
	// (JSON.stringify drops undefined, matching the official CLI).
	// config.environment is the runtime platform string (NOT "production",
	// which is the x-cli-environment header value instead).
	//
	// Git-related fields are seeded from a per-apiKey RNG so they stay stable
	// across requests in the same process but vary per account.
	apiKey := e.resolveAPIKey(auth)
	session := helps.CCSessionContextFor(apiKey)
	structureJSON, _ := json.Marshal(session.Structure)
	commitsJSON, _ := json.Marshal(session.RecentCommits)
	body := fmt.Sprintf(
		`{"params":{%s},"permissionMode":"standard","config":{"environment":%s,"workingDir":%s,"date":"%s","structure":%s,"isGitRepo":%t,"currentBranch":%s,"mainBranch":%s,"gitStatus":%s,"recentCommits":%s},"memory":null,"taste":null,"skills":null}`,
		params,
		ccEncode(session.Environment),
		ccEncode(session.WorkingDir),
		time.Now().UTC().Format("2006-01-02"),
		string(structureJSON),
		session.IsGitRepo,
		ccEncode(session.CurrentBranch),
		ccEncode(session.MainBranch),
		ccEncode(session.GitStatus),
		string(commitsJSON),
	)

	// Official CLI: threadId is included only when it is a valid UUID
	// (toWireThreadId). Our per-apiKey session id is UUID-shaped.
	sessionID := e.resolveString(auth, "session_id", "")
	if sessionID == "" {
		sessionID = helps.CCSessionIDFor(apiKey)
	}
	if ccIsUUID(sessionID) {
		body, _ = ojson.Set(body, "threadId", sessionID)
	}

	if sysPrompt != "" {
		body, _ = ojson.Set(body, "params.system", sysPrompt)
	}

	if effort := resolveCommandCodeReasoningEffort(req.Model, translated); effort != "" {
		body, _ = ojson.Set(body, "params.reasoning_effort", effort)
	}
	if temp := ojson.GetBytes(translated, "temperature"); temp.Exists() {
		body, _ = ojson.Set(body, "params.temperature", temp.Value())
	}
	if toolChoice := ojson.GetBytes(translated, "tool_choice"); toolChoice.Exists() && toolChoice.IsObject() {
		body, _ = ojson.SetRaw(body, "params.tool_choice", toolChoice.Raw)
	}
	if parallelToolCalls := ojson.GetBytes(translated, "parallel_tool_calls"); parallelToolCalls.Exists() {
		body, _ = ojson.Set(body, "params.parallel_tool_calls", parallelToolCalls.Bool())
	}

	log.Infof("[commandcode] built request body: targetModel=%s srcFormat=%s bodyPreview=%s",
		model, opts.SourceFormat, summary([]byte(body), 400))

	return []byte(body)
}

// resolveCommandCodeReasoningEffort determines the canonical reasoning_effort
// string ("low", "medium", "high", "xhigh", "max") for CommandCode, or "off"
// for models whose catalog reasoningEfforts include "off" when thinking was
// explicitly disabled, or empty string if reasoning should be omitted (e.g.
// disabled on a model without an "off" effort, or unsupported).
//
// Priority order:
// 1. Model name suffix (e.g. "model(high)", "model(16384)", "model(none)")
// 2. Body reasoning_effort in translated payload
func resolveCommandCodeReasoningEffort(model string, translated []byte) string {
	// createModelClient gates reasoning_effort on the registry's
	// supportsThinking (catalog reasoningEfforts non-empty). Models known
	// to have no reasoning efforts never receive the parameter. Unknown
	// (non-catalog) ids are not in the set and keep the proxy passthrough.
	if commandCodeNoThinkingModels[canonicalizeCommandCodeModel(model)] {
		return ""
	}
	parsed := thinking.ParseSuffix(model)
	if parsed.HasSuffix && parsed.RawSuffix != "" {
		if effort, ok := normalizeCommandCodeReasoningEffort(parsed.RawSuffix); ok {
			return effort
		}
		if isCommandCodeDisabledEffort(parsed.RawSuffix) {
			return commandCodeOffEffort(model)
		}
	}

	if re := ojson.GetBytes(translated, "reasoning_effort"); re.Exists() {
		switch re.Type {
		case ojson.String:
			if effort, ok := normalizeCommandCodeReasoningEffort(re.String()); ok {
				return effort
			}
			if isCommandCodeDisabledEffort(re.String()) {
				return commandCodeOffEffort(model)
			}
		case ojson.Number:
			if effort, ok := normalizeCommandCodeBudget(int(re.Int())); ok {
				return effort
			}
			if re.Int() <= 0 {
				return commandCodeOffEffort(model)
			}
		case ojson.True:
			return string(thinking.LevelHigh)
		}
	}
	return ""
}

// normalizeCommandCodeReasoningEffort maps effort strings to valid CommandCode
// options ("low", "medium", "high", "xhigh", "max") or returns ("", false)
// if reasoning is disabled or unrecognized.
func normalizeCommandCodeReasoningEffort(val string) (string, bool) {
	val = strings.ToLower(strings.TrimSpace(val))
	switch val {
	case "low", "medium", "high", "xhigh", "max":
		return val, true
	case "minimal":
		return string(thinking.LevelLow), true
	case "auto":
		return string(thinking.LevelHigh), true
	default:
		// Check if it's a numeric budget string (e.g. "16384")
		if budget, err := strconv.Atoi(val); err == nil {
			return normalizeCommandCodeBudget(budget)
		}
		return "", false
	}
}

// isCommandCodeDisabledEffort reports whether val represents an explicitly disabled thinking setting.
func isCommandCodeDisabledEffort(val string) bool {
	val = strings.ToLower(strings.TrimSpace(val))
	switch val {
	case "none", "off", "0", "false", "":
		return true
	default:
		if budget, err := strconv.Atoi(val); err == nil && budget <= 0 {
			return true
		}
		return false
	}
}

// commandCodeOffEffortModels is the set of catalog models whose reasoningEfforts
// include "off" in command-code@1.96.1. The official CLI sends
// reasoning_effort:"off" for these models when the configured effort is off
// (createModelClient gates on supportsThinking && isThinkingEffort("off"));
// MiMo V2.6 Pro, Pro UltraSpeed and Flash gained the "off" effort in 1.96.1.
var commandCodeOffEffortModels = map[string]bool{
	"deepseek/deepseek-v4-flash":             true,
	"deepseek/deepseek-v4-flash-vision-exp":  true,
	"deepseek/deepseek-v4-pro":               true,
	"deepseek/deepseek-v4.1-flash":           true,
	"deepseek/deepseek-v4.1-flash-fast":      true,
	"deepseek/deepseek-v4.1-flash-ultrafast": true,
	"Qwen/Qwen4-Max":                         true,
	"stealth/crux-alpha:free":                true,
	"tencent/hy4-flash":                      true,
	"thinkingmachines/inkling-2-mini":        true,
	"xiaomi/mimo-v2.6-flash":                 true,
	"xiaomi/mimo-v2.6-pro":                   true,
	"xiaomi/mimo-v2.6-pro-ultraspeed":        true,
}

// commandCodeHiddenModels is the set of catalog ids with hidden=true in the
// command-code@1.96.1 catalog (stealth/tinsel-alpha:free was hidden by the
// remote effective catalog instead). They are not advertised by
// GetCommandCodeModels, but
// the CLI's findCatalogModel still resolves them (exact then
// case-insensitive), so canonicalization must recognize their casing.
var commandCodeHiddenModels = map[string]bool{
	"MiniMaxAI/MiniMax-M3-Free":             true,
	"inclusionai/ling-3.1-flash-1019:free":  true,
	"inclusionai/ling-3.1-flash:free":       true,
	"meituan/LongCat-2.0:free":              true,
	"minimax/minimax-m2.7-free":             true,
	"minimax/minimax-m3-free":               true,
	"minimax/minimax-m3.1-flash:free":       true,
	"ornith/ornith-1.5-122b:free":           true,
	"poolside/laguna-s-2.1-free":            true,
	"recursive/flint-v1.0:free":             true,
	"reflection/beam:free":                  true,
	"stealth/crouton-alpha":                 true,
	"stealth/pixel-canary":                  true,
	"stealth/space-bunny-alpha":             true,
	"stealth/tinsel-alpha:free":             true,
	"stepfun/Step-5-Preview":                true,
	"tencent/Hy3":                           true,
	"thinkingmachines/inkling-2-small:free": true,
	"xiaomi/mimo-v2.5":                      true,
	"xiaomi/mimo-v2.5-pro":                  true,
}

// commandCodeHiddenModelMaxTokens carries the maxOutputTokens advertised by
// the hidden catalog entries that set one in command-code@1.96.1, so the
// max_tokens clamp covers hidden ids the same way it covers advertised ones.
var commandCodeHiddenModelMaxTokens = map[string]int{
	"inclusionai/ling-3.1-flash-1019:free":  262144,
	"poolside/laguna-s-2.1-free":            32768,
	"reflection/beam:free":                  131072,
	"stealth/crouton-alpha":                 943718,
	"thinkingmachines/inkling-2-small:free": 131072,
}

// commandCodeNoThinkingModels is the set of catalog models whose
// reasoningEfforts is null/empty in command-code@1.96.1. The official CLI's
// registry reports supportsThinking=false for them, and createModelClient
// then omits reasoning_effort from the /v1/generate params entirely.
var commandCodeNoThinkingModels = map[string]bool{
	"MiniMaxAI/MiniMax-M2.5":              true,
	"MiniMaxAI/MiniMax-M2.7":              true,
	"Qwen/Qwen3.6-Max-Preview":            true,
	"Qwen/Qwen3.6-Plus":                   true,
	"Qwen/Qwen3.7-Flash":                  true,
	"Qwen/Qwen3.7-Max":                    true,
	"Qwen/Qwen3.7-Plus":                   true,
	"claude-haiku-4-5-20251001":           true,
	"inclusionai/ling-3.1-flash:free":     true,
	"meituan/LongCat-2.0":                 true,
	"meituan/LongCat-2.0:free":            true,
	"minimax/minimax-m2.7-free":           true,
	"moonshotai/Kimi-K2.5":                true,
	"moonshotai/Kimi-K2.6":                true,
	"moonshotai/Kimi-K2.7-Code":           true,
	"moonshotai/Kimi-K2.7-Code-Highspeed": true,
	"nvidia/nemotron-3-ultra-550b-a55b":   true,
	"ornith/ornith-1.5-122b":              true,
	"ornith/ornith-1.5-122b:free":         true,
	"poolside/laguna-s-2.1-free":          true,
	"recursive/flint-v1.0:free":           true,
	"recursive/flint-v1.1:free":           true,
	"stealth/pixel-canary":                true,
	"stealth/space-bunny-alpha":           true,
	"stealth/tinsel-alpha:free":           true,
	"stepfun/Step-3.5-Flash":              true,
	"stepfun/Step-3.7-Flash":              true,
	"tencent/Hy3":                         true,
	"tencent/hy3-paid":                    true,
	"thinkingmachines/inkling":            true,
	"thinkingmachines/inkling-small":      true,
	"xiaomi/mimo-v2.5":                    true,
	"xiaomi/mimo-v2.5-pro":                true,
	"zai-org/GLM-5":                       true,
	"zai-org/GLM-5.1":                     true,
	"zai-org/GLM-5.2-Fast":                true,
}

// commandCodeTextOnlyModels is the set of catalog models whose
// inputModalities do not include "image" in command-code@1.96.1. For these
// models the official CLI strips image blocks before posting to
// /v1/generate (stripImages in createModelClient), replacing the images in
// the last image-bearing user message with numbered text markers.
var commandCodeTextOnlyModels = map[string]bool{
	"MiniMaxAI/MiniMax-M2.5":               true,
	"MiniMaxAI/MiniMax-M2.7":               true,
	"Qwen/Qwen3.6-Max-Preview":             true,
	"Qwen/Qwen3.7-Max":                     true,
	"amazon/ergo-1.0":                      true,
	"deepseek/deepseek-v4-flash":           true,
	"deepseek/deepseek-v4-flash-fast":      true,
	"deepseek/deepseek-v4-pro":             true,
	"inclusionai/ling-3.1-flash":           true,
	"inclusionai/ling-3.1-flash-1019":      true,
	"inclusionai/ling-3.1-flash-1019:free": true,
	"inclusionai/ling-3.1-flash:free":      true,
	"meituan/LongCat-2.0":                  true,
	"meituan/LongCat-2.0:free":             true,
	"minimax/minimax-m2.7-free":            true,
	"nvidia/nemotron-3-ultra-550b-a55b":    true,
	"poolside/laguna-s-2.1-free":           true,
	"recursive/flint-v1.0:free":            true,
	"recursive/flint-v1.1:free":            true,
	"reflection/beam-contributor:free":     true,
	"reflection/beam:free":                 true,
	"stealth/glyph-cluster:free":           true,
	"stepfun/Step-3.5-Flash":               true,
	"tencent/Hy3":                          true,
	"tencent/hy3-paid":                     true,
	"tencent/hy4-preview":                  true,
	"xiaomi/mimo-v2.5-pro":                 true,
	"zai-org/GLM-5":                        true,
	"zai-org/GLM-5.1":                      true,
	"zai-org/GLM-5.2":                      true,
	"zai-org/GLM-5.2-Fast":                 true,
	"zai-org/GLM-5.3":                      true,
}

// commandCodeOffEffort returns "off" when the model advertises an "off"
// reasoning effort in the catalog, and "" otherwise (the effort is omitted).
func commandCodeOffEffort(model string) string {
	if commandCodeOffEffortModels[canonicalizeCommandCodeModel(model)] {
		return "off"
	}
	return ""
}

// normalizeCommandCodeBudget maps numeric token budgets to CommandCode discrete levels.
func normalizeCommandCodeBudget(budget int) (string, bool) {
	switch {
	case budget <= 0:
		return "", false
	case budget <= 1024:
		return string(thinking.LevelLow), true
	case budget <= 8192:
		return string(thinking.LevelMedium), true
	case budget <= 24576:
		return string(thinking.LevelHigh), true
	default:
		return string(thinking.LevelXHigh), true
	}
}

// ccDateSuffixRegex matches an 8-digit date suffix (e.g. -20250514 or @20250514)
// matching Pr in command-code@1.96.1 dist/cli.mjs (unchanged since 1.44.0).
var ccDateSuffixRegex = regexp.MustCompile(`[-@]\d{8}$`)

// canonicalizeCommandCodeModel maps client/billing model ids to the canonical
// form used by command-code@1.96.1 on the /v1/generate wire (params.model).
//
// It mirrors the CLI's canonicalizeModelId / tryResolveCanonical chain:
//  1. billing prefixes (anthropic:/openai:) and thinking suffixes are dropped;
//  2. the id-replacement map (deprecated ids and case aliases) is applied;
//  3. a case-insensitive lookup in the known-id catalog restores the catalog's
//     exact casing;
//  4. only when the id is still unknown is an 8-digit date suffix ([-@]\d{8}$)
//     stripped, then steps 2-3 are retried; if the stripped id is still
//     unknown the original id is kept (resolveKnownCatalogModel returns
//     undefined and canonicalizeModelId falls back to e.model).
//
// Step 3 matters for ids whose tail looks like a date but is part of the model
// version, e.g. "claude-sonnet-5-5" and "claude-opus-5-5": stripping first would
// turn them into "claude-sonnet-5" / "claude-opus-5" and silently route the
// request to a different model.
func canonicalizeCommandCodeModel(model string) string {
	model = strings.TrimSpace(model)
	if model == "" {
		return model
	}
	parsed := thinking.ParseSuffix(model)
	base := parsed.ModelName
	if base == "" {
		base = model
	}
	lower := strings.ToLower(base)
	switch {
	case strings.HasPrefix(lower, "anthropic:"):
		base = base[len("anthropic:"):]
	case strings.HasPrefix(lower, "openai:"):
		base = base[len("openai:"):]
	}
	if repl, ok := commandCodeDeprecatedModels[strings.ToLower(base)]; ok {
		return repl
	} else if repl, ok := commandCodeDeprecatedModels[base]; ok {
		return repl
	}
	if known, ok := findKnownCommandCodeModel(base); ok {
		return known
	}
	// Unknown id: fall back to the CLI's 8-digit date-suffix stripping. The
	// stripped form is only used when it resolves to a known id; otherwise
	// the original id is preserved (canonicalizeModelId's ?? e.model).
	if stripped := ccDateSuffixRegex.ReplaceAllString(base, ""); stripped != "" && stripped != base {
		if repl, ok := commandCodeDeprecatedModels[strings.ToLower(stripped)]; ok {
			return repl
		} else if repl, ok := commandCodeDeprecatedModels[stripped]; ok {
			return repl
		}
		if known, ok := findKnownCommandCodeModel(stripped); ok {
			return known
		}
	}
	return base
}

// commandCodeKnownModels caches the lower-cased catalog ids of
// registry.GetCommandCodeModels() so the per-request canonicalization above
// stays allocation-free.
var commandCodeKnownModels = sync.OnceValue(func() map[string]string {
	models := registry.GetCommandCodeModels()
	set := make(map[string]string, len(models))
	for _, info := range models {
		if info == nil {
			continue
		}
		if id := strings.TrimSpace(info.ID); id != "" {
			set[strings.ToLower(id)] = id
		}
	}
	// Hidden catalog ids are not advertised, but the CLI's findCatalogModel
	// searches the full catalog, so their casing is resolved here too.
	for id := range commandCodeHiddenModels {
		set[strings.ToLower(id)] = id
	}
	return set
})

// findKnownCommandCodeModel resolves a catalog id case-insensitively and returns
// the catalog's exact spelling, mirroring findKnownById in the official CLI.
func findKnownCommandCodeModel(model string) (string, bool) {
	id, ok := commandCodeKnownModels()[strings.ToLower(strings.TrimSpace(model))]
	return id, ok
}

// commandCodeModelMaxTokens caches the catalog's per-model output ceilings
// (catalog maxOutputTokens) keyed by the catalog id, so the per-request clamp
// below stays allocation-free.
//
// The lookup is deliberately scoped to the commandcode catalog: bare ids like
// "claude-sonnet-5" or "gpt-5.5" also exist in the Claude/Codex catalogs with
// their own (lower) output ceilings, and a cross-provider lookup would silently
// apply the wrong one.
var commandCodeModelMaxTokens = sync.OnceValue(func() map[string]int {
	models := registry.GetCommandCodeModels()
	set := make(map[string]int, len(models))
	for _, info := range models {
		if info == nil || info.MaxCompletionTokens <= 0 {
			continue
		}
		if id := strings.TrimSpace(info.ID); id != "" {
			set[id] = info.MaxCompletionTokens
		}
	}
	for id, cap := range commandCodeHiddenModelMaxTokens {
		set[id] = cap
	}
	return set
})

// clampCommandCodeMaxTokens caps the requested max_tokens for the model.
//
// The official CLI clamps in two places before posting to /v1/generate:
//   - clampMaxOutputTokens2 / resolveMaxOutputTokens cap the request to the
//     catalog entry's maxOutputTokens when the entry advertises one;
//   - the /v1/generate schema rejects params.max_tokens > 200000 outright.
//
// Without the schema clamp a client that asks for more (e.g. a Codex-style
// max_output_tokens of 384000) is rejected upstream with
// 400 BAD_REQUEST: 'Too big: expected number to be <=200000 at
// "params.max_tokens"'.
func clampCommandCodeMaxTokens(model string, maxTokens int64) int64 {
	if cap, ok := commandCodeModelMaxTokens()[model]; ok && maxTokens > int64(cap) {
		maxTokens = int64(cap)
	}
	if maxTokens > ccMaxOutputTokens {
		maxTokens = ccMaxOutputTokens
	}
	if maxTokens < 1 {
		maxTokens = ccDefaultMaxTokens
	}
	return maxTokens
}

// commandCodeDeprecatedModels mirrors the command-code@1.96.1 replacement maps
// (the id-replacement map plus the renamed-id map in dist/cli.mjs).
var commandCodeDeprecatedModels = map[string]string{
	"claude-sonnet-4-20250514":   "claude-sonnet-4-6",
	"claude-sonnet-4-5-20250929": "claude-sonnet-4-6",
	"claude-opus-4-5-20251101":   "claude-opus-4-7",
	"claude-opus-4-6":            "claude-opus-4-7",
	"claude-haiku-4-5":           "claude-haiku-4-5-20251001",
	"tencent/hy3":                "tencent/Hy3", // case-normalize free id
	"tencent/HY3":                "tencent/Hy3",
	// MiniMax M3.1 Flash left preview in 1.88.0.
	"minimax/minimax-m3.1-flash-preview":      "minimax/minimax-m3.1-flash",
	"minimax/minimax-m3.1-flash-preview:free": "minimax/minimax-m3.1-flash:free",
}

// ccIsUUID reports whether s looks like a UUID (8-4-4-4-12 hex), matching the
// official CLI's toWireThreadId zod uuid check at a practical level.
func ccIsUUID(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i, c := range s {
		switch i {
		case 8, 13, 18, 23:
			if c != '-' {
				return false
			}
		default:
			if (c < '0' || c > '9') && (c < 'a' || c > 'f') && (c < 'A' || c > 'F') {
				return false
			}
		}
	}
	return true
}

func summary(s []byte, n int) string {
	if len(s) <= n {
		return string(s)
	}
	return string(s[:n]) + "..."
}

// ccDecompressBody decompresses an HTTP response body based on the
// Content-Encoding header. Supports gzip, deflate, and brotli (br).
// If encoding is empty or "identity", the body is returned as-is.
func ccDecompressBody(r io.Reader, encoding string) ([]byte, error) {
	switch strings.ToLower(strings.TrimSpace(encoding)) {
	case "", "identity":
		return io.ReadAll(r)
	case "gzip":
		gz, errGz := gzip.NewReader(r)
		if errGz != nil {
			return nil, fmt.Errorf("commandcode: gzip decompress init failed: %w", errGz)
		}
		defer gz.Close()
		return io.ReadAll(gz)
	case "deflate":
		fl := flate.NewReader(r)
		defer fl.Close()
		return io.ReadAll(fl)
	case "br":
		return io.ReadAll(brotli.NewReader(r))
	default:
		return io.ReadAll(r)
	}
}

// convertMessagesForCC converts OpenAI-format messages to command-code format:
// - Filters system messages (returns them separately as the second return value)
// - Converts string content to array-of-blocks format
func convertMessagesForCC(translated []byte) (messages, system string) {
	msgs := ojson.GetBytes(translated, "messages")
	if !msgs.Exists() {
		return "[]", ""
	}

	pairedToolCallIDs := commandCodePairedToolCallIDs(msgs)
	var converted []json.RawMessage
	for _, msg := range msgs.Array() {
		role := msg.Get("role").String()
		if role == "" {
			continue
		}
		if role == "system" {
			if content := msg.Get("content"); content.Exists() {
				system = content.String()
			}
			continue
		}
		if role == "tool" {
			toolCallID := msg.Get("tool_call_id").String()
			if toolCallID == "" || !pairedToolCallIDs[toolCallID] {
				continue
			}
			toolName := commandCodeToolNameForID(msgs, toolCallID)
			toolContent := msg.Get("content").String()
			contentJSON := fmt.Sprintf(`[{"type":"tool-result","toolCallId":%s,"toolName":%s,"output":{"type":"text","value":%s}}]`,
				ccEncode(toolCallID), ccEncode(toolName), ccEncode(toolContent))
			converted = append(converted, json.RawMessage(
				fmt.Sprintf(`{"role":"tool","content":%s}`, contentJSON),
			))
			continue
		}
		content := msg.Get("content")
		contentJSON := commandCodeMessageContent(content)
		if role == "assistant" {
			contentJSON = commandCodeAssistantContent(msg, contentJSON, pairedToolCallIDs)
		}
		if contentJSON == "" || contentJSON == "[]" {
			if role == "assistant" {
				continue
			}
			contentJSON = "[]"
		}
		converted = append(converted, json.RawMessage(
			fmt.Sprintf(`{"role":%s,"content":%s}`, ccEncode(role), contentJSON),
		))
	}

	if len(converted) == 0 {
		return "[]", system
	}

	var sb strings.Builder
	sb.WriteByte('[')
	for i, m := range converted {
		if i > 0 {
			sb.WriteByte(',')
		}
		sb.Write(m)
	}
	sb.WriteByte(']')
	return sb.String(), system
}

func commandCodePairedToolCallIDs(msgs ojson.Result) map[string]bool {
	callIDs := make(map[string]bool)
	resultIDs := make(map[string]bool)
	for _, msg := range msgs.Array() {
		switch msg.Get("role").String() {
		case "assistant":
			for _, toolCall := range msg.Get("tool_calls").Array() {
				if id := toolCall.Get("id").String(); id != "" {
					callIDs[id] = true
				}
			}
			for _, part := range msg.Get("content").Array() {
				if part.Get("type").String() == "tool-call" {
					if id := part.Get("toolCallId").String(); id != "" {
						callIDs[id] = true
					}
				}
			}
		case "tool":
			if id := msg.Get("tool_call_id").String(); id != "" {
				resultIDs[id] = true
			}
		}
	}

	paired := make(map[string]bool)
	for id := range callIDs {
		if resultIDs[id] {
			paired[id] = true
		}
	}
	return paired
}

func commandCodeToolNameForID(msgs ojson.Result, toolCallID string) string {
	for _, msg := range msgs.Array() {
		if msg.Get("role").String() != "assistant" {
			continue
		}
		for _, toolCall := range msg.Get("tool_calls").Array() {
			if toolCall.Get("id").String() == toolCallID {
				return toolCall.Get("function.name").String()
			}
		}
		for _, part := range msg.Get("content").Array() {
			if part.Get("type").String() == "tool-call" && part.Get("toolCallId").String() == toolCallID {
				return part.Get("toolName").String()
			}
		}
	}
	return ""
}

func commandCodeMessageContent(content ojson.Result) string {
	if !content.Exists() {
		return "[]"
	}
	if content.Type == ojson.String {
		return fmt.Sprintf(`[{"type":"text","text":%s}]`, ccEncode(content.String()))
	}
	if content.IsArray() {
		return formatCommandCodeContentArray(content)
	}
	if content.Raw != "" && content.Raw != "null" {
		return fmt.Sprintf(`[{"type":"text","text":%s}]`, ccEncode(content.String()))
	}
	return "[]"
}

// formatCommandCodeContentArray converts message content blocks into the wire
// shape expected by command-code@1.96.1 (toWireMessages in dist/cli.mjs).
// Text blocks are formatted as {"type":"text","text":...}, and image blocks
// (OpenAI image_url or Anthropic image) are formatted as
// {"type":"image","image":<url or dataURL>,"mimeType":<mimeType>}.
func formatCommandCodeContentArray(content ojson.Result) string {
	var parts []string
	for _, item := range content.Array() {
		itemType := item.Get("type").String()
		switch itemType {
		case "text":
			text := item.Get("text").String()
			parts = append(parts, fmt.Sprintf(`{"type":"text","text":%s}`, ccEncode(text)))
		case "image_url":
			url := item.Get("image_url.url").String()
			if url == "" {
				url = item.Get("url").String()
			}
			mimeType := "image/jpeg"
			if strings.HasPrefix(url, "data:") {
				if semi := strings.Index(url, ";"); semi > 5 {
					mimeType = url[5:semi]
				}
			}
			parts = append(parts, fmt.Sprintf(`{"type":"image","image":%s,"mimeType":%s}`, ccEncode(url), ccEncode(mimeType)))
		case "image":
			if src := item.Get("source"); src.Exists() {
				mediaType := src.Get("media_type").String()
				if mediaType == "" {
					mediaType = "image/jpeg"
				}
				data := src.Get("data").String()
				dataURL := fmt.Sprintf("data:%s;base64,%s", mediaType, data)
				parts = append(parts, fmt.Sprintf(`{"type":"image","image":%s,"mimeType":%s}`, ccEncode(dataURL), ccEncode(mediaType)))
			} else {
				parts = append(parts, item.Raw)
			}
		default:
			parts = append(parts, item.Raw)
		}
	}
	if len(parts) == 0 {
		return "[]"
	}
	return "[" + strings.Join(parts, ",") + "]"
}

func commandCodeAssistantContent(msg ojson.Result, contentJSON string, pairedToolCallIDs map[string]bool) string {
	var parts []json.RawMessage
	content := msg.Get("content")
	if content.Type == ojson.String && content.String() != "" {
		parts = append(parts, json.RawMessage(fmt.Sprintf(`{"type":"text","text":%s}`, ccEncode(content.String()))))
	} else if content.IsArray() {
		for _, part := range content.Array() {
			if part.Get("type").String() == "tool-call" {
				id := part.Get("toolCallId").String()
				if id == "" || !pairedToolCallIDs[id] {
					continue
				}
				parts = append(parts, json.RawMessage(part.Raw))
				continue
			}
			parts = append(parts, json.RawMessage(part.Raw))
		}
	}

	for _, toolCall := range msg.Get("tool_calls").Array() {
		id := toolCall.Get("id").String()
		if id == "" || !pairedToolCallIDs[id] {
			continue
		}
		name := toolCall.Get("function.name").String()
		args := jsonObjectRaw(toolCall.Get("function.arguments"))
		parts = append(parts, json.RawMessage(
			fmt.Sprintf(`{"type":"tool-call","toolCallId":%s,"toolName":%s,"input":%s}`,
				ccEncode(id), ccEncode(name), args),
		))
	}

	if len(parts) == 0 {
		return contentJSON
	}
	var sb strings.Builder
	sb.WriteByte('[')
	for i, part := range parts {
		if i > 0 {
			sb.WriteByte(',')
		}
		sb.Write(part)
	}
	sb.WriteByte(']')
	return sb.String()
}

// ccTextOnlyImageOmitted mirrors gM in command-code@1.96.1: the placeholder
// text the CLI substitutes when stripping images leaves a user message empty.
const ccTextOnlyImageOmitted = "[image omitted: the active model is text-only]"

// commandCodeVisionMarker mirrors hM in command-code@1.96.1: the numbered
// text marker substituted for an image block in the last image-bearing user
// message when the active model cannot view images.
func commandCodeVisionMarker(index int) string {
	return fmt.Sprintf("<attached_image index=\"%d\">\nAn image is attached here. You cannot view it directly. If a vision tool is available, call it with image_index=%d to read the image; otherwise tell the user you cannot see images.\n</attached_image>", index, index)
}

// commandCodeStripImages mirrors stripImages in command-code@1.96.1
// (createModelClient): when the canonical model is a known text-only catalog
// model, image blocks are replaced in the converted wire messages. Images in
// the last user message containing images become numbered vision markers;
// images in earlier user messages are dropped, and a message left empty is
// replaced with the text-only omission placeholder. Models that are unknown
// or support images keep their messages untouched (the CLI's registry
// reports supportsVision=true when the catalog has no modality entry).
func commandCodeStripImages(model, messages string) string {
	if !commandCodeTextOnlyModels[model] {
		return messages
	}
	type wireMessage struct {
		Role    string            `json:"role"`
		Content []json.RawMessage `json:"content"`
	}
	var msgs []wireMessage
	if err := json.Unmarshal([]byte(messages), &msgs); err != nil {
		return messages
	}
	lastImageMsg := -1
	for i, m := range msgs {
		if m.Role != "user" {
			continue
		}
		for _, block := range m.Content {
			if ojson.GetBytes(block, "type").String() == "image" {
				lastImageMsg = i
				break
			}
		}
	}
	if lastImageMsg < 0 {
		return messages
	}
	changed := false
	for i := range msgs {
		if msgs[i].Role != "user" {
			continue
		}
		var out []json.RawMessage
		imageIndex := 0
		for _, block := range msgs[i].Content {
			if ojson.GetBytes(block, "type").String() == "image" {
				changed = true
				if i == lastImageMsg {
					imageIndex++
					marker := fmt.Sprintf(`{"type":"text","text":%s}`, ccEncode(commandCodeVisionMarker(imageIndex)))
					out = append(out, json.RawMessage(marker))
				}
				continue
			}
			out = append(out, block)
		}
		if len(out) == 0 {
			out = []json.RawMessage{json.RawMessage(fmt.Sprintf(`{"type":"text","text":%s}`, ccEncode(ccTextOnlyImageOmitted)))}
		}
		msgs[i].Content = out
	}
	if !changed {
		return messages
	}
	encoded, err := json.Marshal(msgs)
	if err != nil {
		return messages
	}
	return string(encoded)
}

func convertToolsForCC(translated []byte) string {
	tools := ojson.GetBytes(translated, "tools")
	if !tools.Exists() || !tools.IsArray() {
		return "[]"
	}

	// toWireTools in command-code@1.96.1 emits {name, description, input_schema}
	// only — no "type":"function" wrapper field.
	var converted []json.RawMessage
	for _, tool := range tools.Array() {
		name := tool.Get("function.name").String()
		description := tool.Get("function.description").String()
		inputSchema := tool.Get("function.parameters")
		if name == "" {
			name = tool.Get("name").String()
			description = tool.Get("description").String()
			inputSchema = tool.Get("input_schema")
			if !inputSchema.Exists() {
				inputSchema = tool.Get("parameters")
			}
		}
		if name == "" {
			continue
		}

		item := []byte(`{"name":"","input_schema":{}}`)
		item, _ = ojson.SetBytes(item, "name", name)
		if description != "" {
			item, _ = ojson.SetBytes(item, "description", description)
		}
		if inputSchema.Exists() && inputSchema.Raw != "" && inputSchema.Raw != "null" {
			item, _ = ojson.SetRawBytes(item, "input_schema", []byte(inputSchema.Raw))
		}
		converted = append(converted, json.RawMessage(item))
	}

	if len(converted) == 0 {
		return "[]"
	}
	var sb strings.Builder
	sb.WriteByte('[')
	for i, tool := range converted {
		if i > 0 {
			sb.WriteByte(',')
		}
		sb.Write(tool)
	}
	sb.WriteByte(']')
	return sb.String()
}

func jsonObjectRaw(value ojson.Result) string {
	if !value.Exists() {
		return "{}"
	}
	if value.IsObject() {
		return value.Raw
	}
	if value.Type == ojson.String {
		raw := strings.TrimSpace(value.String())
		if raw != "" && ojson.Valid(raw) && ojson.Parse(raw).IsObject() {
			return raw
		}
	}
	return "{}"
}

func (e *CommandCodeExecutor) convertNonStreamToOpenAI(body []byte) ([]byte, usage.Detail) {
	zero := usage.Detail{}

	// If the response is already OpenAI-compatible, pass through
	if ojson.GetBytes(body, "choices").Exists() {
		return body, parseOpenAIUsage(body)
	}

	// Parse command-code response format (might be a single text object)
	text := ojson.GetBytes(body, "text").String()
	if text == "" {
		text = ojson.GetBytes(body, "content").String()
	}
	if text == "" {
		// Try parsing as array of text-delta-type events
		if ojson.ValidBytes(body) {
			var result bytes.Buffer
			arr := ojson.ParseBytes(body)
			if arr.IsArray() {
				for _, evt := range arr.Array() {
					if evt.Get("type").String() == "text-delta" {
						result.WriteString(evt.Get("text").String())
					}
				}
				text = result.String()
			}
		}
	}
	if text == "" {
		return body, zero
	}

	openAIResp := fmt.Sprintf(`{"id":"chatcmpl-%s","object":"chat.completion","created":0,"model":"commandcode","choices":[{"index":0,"message":{"role":"assistant","content":%s},"finish_reason":"stop"}]}`,
		uuid.New().String(), ccEncode(text))

	var detail usage.Detail
	if u := ojson.GetBytes(body, "usage"); u.Exists() {
		detail = usage.Detail{
			InputTokens:  u.Get("input_tokens").Int(),
			OutputTokens: u.Get("output_tokens").Int(),
		}
		detail.TotalTokens = detail.InputTokens + detail.OutputTokens
	}
	return []byte(openAIResp), detail
}

func ccEncode(v string) string {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v)
	b := buf.Bytes()
	if len(b) > 0 && b[len(b)-1] == '\n' {
		b = b[:len(b)-1]
	}
	return string(b)
}

func buildCCChunk(text string) []byte {
	return []byte(fmt.Sprintf(`data: {"id":"chatcmpl-cc","object":"chat.completion.chunk","created":0,"model":"commandcode","choices":[{"index":0,"delta":{"content":%s},"finish_reason":null}]}`, ccEncode(text)))
}

// buildCCReasoningChunk emits an OpenAI-style reasoning_content delta for
// command-code "reasoning-delta" stream events (added in recent CLI releases).
func buildCCReasoningChunk(text string) []byte {
	return []byte(fmt.Sprintf(`data: {"id":"chatcmpl-cc","object":"chat.completion.chunk","created":0,"model":"commandcode","choices":[{"index":0,"delta":{"reasoning_content":%s},"finish_reason":null}]}`, ccEncode(text)))
}

func buildCCToolCallChunk(index int, id, name, arguments string) []byte {
	return []byte(fmt.Sprintf(`data: {"id":"chatcmpl-cc","object":"chat.completion.chunk","created":0,"model":"commandcode","choices":[{"index":0,"delta":{"tool_calls":[{"index":%d,"id":%s,"type":"function","function":{"name":%s,"arguments":%s}}]},"finish_reason":null}]}`,
		index, ccEncode(id), ccEncode(name), ccEncode(arguments)))
}

func emitCommandCodeTranslatedStreamChunk(ctx context.Context, out chan<- cliproxyexecutor.StreamChunk, to, responseFormat sdktranslator.Format, model string, originalRequest, request, chunk []byte, param *any) {
	chunks := sdktranslator.TranslateStream(ctx, to, responseFormat, model, originalRequest, request, chunk, param)
	for _, c := range chunks {
		select {
		case out <- cliproxyexecutor.StreamChunk{Payload: c}:
		case <-ctx.Done():
			return
		}
	}
}

func buildCCFinishChunk(promptTokens, completionTokens, cachedTokens int64, finishReason string) []byte {
	if finishReason == "" {
		finishReason = "stop"
	}
	if promptTokens > 0 || completionTokens > 0 || cachedTokens > 0 {
		return []byte(fmt.Sprintf(`data: {"id":"chatcmpl-cc","object":"chat.completion.chunk","created":0,"model":"commandcode","choices":[{"index":0,"delta":{},"finish_reason":%s}],"usage":{"prompt_tokens":%d,"prompt_tokens_details":{"cached_tokens":%d},"completion_tokens":%d,"total_tokens":%d}}`,
			ccEncode(finishReason), promptTokens, cachedTokens, completionTokens, promptTokens+completionTokens))
	}
	return []byte(fmt.Sprintf(`data: {"id":"chatcmpl-cc","object":"chat.completion.chunk","created":0,"model":"commandcode","choices":[{"index":0,"delta":{},"finish_reason":%s}]}`, ccEncode(finishReason)))
}

// commandCodeToolArguments mirrors coerceToolInput in command-code@1.96.1
// (consumeStream): the tool-call event's input (input ?? args) is coerced to
// a JSON object string. A single-element array unwraps to its element, any
// other array becomes {}, a JSON-object string is kept, and anything else
// (plain string, number, null, unparsable text) becomes {} — the CLI's
// bare-string-root schema wrap is not replicated because the proxy stream
// path does not resolve per-tool schemas. The legacy "arguments" field is
// still honored as a last-resort fallback.
func commandCodeToolArguments(line []byte) string {
	for _, path := range []string{"input", "args", "arguments"} {
		value := ojson.GetBytes(line, path)
		if !value.Exists() || value.Type == ojson.Null {
			continue
		}
		return commandCodeCoerceToolInput(value)
	}
	return "{}"
}

func commandCodeCoerceToolInput(value ojson.Result) string {
	if value.IsArray() {
		items := value.Array()
		if len(items) == 1 {
			return commandCodeCoerceToolInput(items[0])
		}
		return "{}"
	}
	if value.IsObject() {
		return value.Raw
	}
	if value.Type == ojson.String {
		raw := strings.TrimSpace(value.String())
		if raw == "" {
			return "{}"
		}
		if parsed := ojson.Parse(raw); parsed.IsObject() {
			return raw
		}
		// JSON scalars ("abc", 42, [...]) and unparsable text coerce to {}
		// in the official CLI.
		return "{}"
	}
	return "{}"
}

// commandCodeCacheWrite1h mirrors readCacheWriteTokens1h in
// command-code@1.96.1: the provider-metadata event carries Anthropic
// 1h-cache write tokens at
// providerMetadata.anthropic.usage.cache_creation.ephemeral_1h_input_tokens.
// Returns (tokens, true) when the event reports a finite non-negative count.
func commandCodeCacheWrite1h(line []byte) (int64, bool) {
	value := ojson.GetBytes(line, "providerMetadata.anthropic.usage.cache_creation.ephemeral_1h_input_tokens")
	if !value.Exists() || value.Type != ojson.Number {
		return 0, false
	}
	if n := value.Int(); n >= 0 {
		return n, true
	}
	return 0, false
}

// commandCodeIsPauseTurn reports whether a "finish" stream event pauses the
// turn, mirroring consumeStream in command-code@1.96.1: the effective reason
// is rawFinishReason ?? finishReason, and the CLI re-posts the request
// (up to ccMaxPauseContinuations times) instead of completing when it is
// exactly "pause_turn".
func commandCodeIsPauseTurn(line []byte) bool {
	reason := ojson.GetBytes(line, "rawFinishReason").String()
	if reason == "" {
		reason = ojson.GetBytes(line, "finishReason").String()
	}
	return reason == "pause_turn"
}

// commandCodeAddCacheWrite1h folds one segment's 1h cache-write count into a
// running total, mirroring addUsage3: the total is present when any segment
// reported a value.
func commandCodeAddCacheWrite1h(total *int64, segment int64, segmentSeen bool) *int64 {
	if !segmentSeen {
		return total
	}
	if total == nil {
		v := segment
		return &v
	}
	*total += segment
	return total
}

// commandCodeCacheWriteTokens mirrors readCapturedCacheWriteTokens in
// command-code@1.96.1: the "cache-write-tokens" stream event carries a
// non-negative cacheWriteTokens count that the CLI merges into usage when the
// finish event did not report one.
func commandCodeCacheWriteTokens(line []byte) int64 {
	value := ojson.GetBytes(line, "cacheWriteTokens")
	if !value.Exists() || value.Type != ojson.Number {
		return 0
	}
	if n := value.Int(); n > 0 {
		return n
	}
	return 0
}

func parseCommandCodeStreamErrorMessage(line []byte) string {
	msg := ojson.GetBytes(line, "error.message").String()
	if msg == "" {
		msg = ojson.GetBytes(line, "error").String()
	}
	if msg == "" {
		return "stream error"
	}
	if idx := strings.Index(msg, "{"); idx != -1 {
		if embedded := ojson.Get(msg[idx:], "error.message"); embedded.Exists() && embedded.String() != "" {
			return embedded.String()
		}
	}
	return msg
}

// commandCodeRefusalFinishReasons mirrors isRefusalFinishReason in
// command-code@1.96.1 (["refusal", "content_filter", "content-filter"]). The CLI's
// isRefusalFinishReason() treats those three as a refusal stop (normalizeStopReason
// reports "refusal", consumedStopReason reports "refusal"), so the proxy maps
// them to OpenAI's content_filter.
var commandCodeRefusalFinishReasons = map[string]bool{
	"refusal":        true,
	"content_filter": true,
	"content-filter": true,
}

// commandCodeIsRefusalFinishReason mirrors isRefusalFinishReason in
// command-code@1.96.1: trim, lowercase, then look up the refusal set.
func commandCodeIsRefusalFinishReason(reason string) bool {
	return commandCodeRefusalFinishReasons[strings.ToLower(strings.TrimSpace(reason))]
}

// commandCodeEventFinishReason resolves the finish reason of a "finish" event,
// mirroring consumedStopReason in command-code@1.96.1: a refusal in either
// finishReason or rawFinishReason wins, then finishReason drives the
// tool_calls / max_tokens mapping, and rawFinishReason is only a fallback when
// finishReason is absent.
func commandCodeEventFinishReason(line []byte, sawToolCall bool) string {
	finishReason := ojson.GetBytes(line, "finishReason").String()
	rawFinishReason := ojson.GetBytes(line, "rawFinishReason").String()
	if commandCodeIsRefusalFinishReason(finishReason) || commandCodeIsRefusalFinishReason(rawFinishReason) {
		return "content_filter"
	}
	if finishReason == "" {
		finishReason = rawFinishReason
	}
	return mapCommandCodeFinishReason(finishReason, sawToolCall)
}

func mapCommandCodeFinishReason(reason string, sawToolCall bool) string {
	if commandCodeIsRefusalFinishReason(reason) {
		return "content_filter"
	}
	switch strings.TrimSpace(reason) {
	case "tool-calls", "tool_calls", "toolUse":
		return "tool_calls"
	case "length", "max_tokens", "max-tokens", "max_output_tokens":
		return "length"
	}
	if sawToolCall {
		return "tool_calls"
	}
	return "stop"
}

// errStreamAborted is the sentinel returned when the command-code stream is
// explicitly aborted by the upstream ("abort" event).
var errStreamAborted = errors.New("commandcode: stream aborted")

// ccStreamSegment is one /v1/generate stream segment as consumed by
// Execute: accumulated content parts, the segment usage detail, the mapped
// finish reason, and whether the segment paused the turn (rawFinishReason
// "pause_turn"), in which case Execute re-posts the request and merges the
// next segment, mirroring createModelClient's continuation loop in
// command-code@1.96.1.
type ccStreamSegment struct {
	text         string
	reasoning    string
	toolCalls    []map[string]any
	detail       usage.Detail
	finishReason string
	pauseTurn    bool
}

// aggregateStreamSegment consumes one line-delimited JSON event stream
// emitted by /v1/generate and returns its accumulated content parts. The
// usage detail mirrors the data reported by the upstream "finish" event
// (plus the separately captured cache-write counts).
func (e *CommandCodeExecutor) aggregateStreamSegment(ctx context.Context, body io.Reader) (ccStreamSegment, error) {
	var (
		accText          strings.Builder
		accReasoning     strings.Builder
		toolCalls        []map[string]any
		promptTokens     int64
		completionTokens int64
		cachedTokens     int64
		cacheWriteTokens int64
		capturedCacheWs  int64
		cacheWrite1h     int64
		cacheWrite1hSeen bool
		finished         bool
		sawToolCall      bool
		finishReason     string
		pauseTurn        bool
		abortErr         error
	)

	scanner := bufio.NewScanner(body)
	scanner.Buffer(nil, 52_428_800)

	for scanner.Scan() {
		line := bytes.TrimSpace(scanner.Bytes())
		appendAPIResponseChunk(ctx, e.cfg, line)
		if len(line) == 0 {
			continue
		}
		if bytes.HasPrefix(line, []byte("data:")) {
			line = bytes.TrimSpace(line[5:])
		}

		chunkType := ojson.GetBytes(line, "type").String()
		switch chunkType {
		case "text-delta":
			if text := ojson.GetBytes(line, "text").String(); text != "" {
				accText.WriteString(text)
			}

		case "reasoning-delta":
			if text := ojson.GetBytes(line, "text").String(); text != "" {
				accReasoning.WriteString(text)
			}

		case "reasoning-start", "reasoning-end", "text-start":
			// Lifecycle markers — accumulated via reasoning-delta.

		case "tool-input-start", "tool-input-delta", "file", "source":
			// 1.96.1 first-token markers; consumeStream does not accumulate them.

		case "tool-call":
			sawToolCall = true
			id := ojson.GetBytes(line, "toolCallId").String()
			if id == "" {
				id = ojson.GetBytes(line, "id").String()
			}
			name := ojson.GetBytes(line, "toolName").String()
			if name == "" {
				name = ojson.GetBytes(line, "name").String()
			}
			if name == "" {
				log.Debugf("commandcode: aggregate skipping tool-call with empty name")
				continue
			}
			arguments := commandCodeToolArguments(line)
			toolCalls = append(toolCalls, map[string]any{
				"id":   id,
				"type": "function",
				"function": map[string]any{
					"name":      name,
					"arguments": arguments,
				},
			})

		case "finish":
			finished = true
			if usageNode := ojson.GetBytes(line, "totalUsage"); usageNode.Exists() {
				promptTokens = usageNode.Get("inputTokens").Int()
				completionTokens = usageNode.Get("outputTokens").Int()
				if cached := usageNode.Get("inputTokenDetails.cacheReadTokens"); cached.Exists() {
					cachedTokens = cached.Int()
				}
				if cacheWrite := usageNode.Get("inputTokenDetails.cacheWriteTokens"); cacheWrite.Exists() && cacheWrite.Int() > 0 {
					cacheWriteTokens = cacheWrite.Int()
				}
			}
			if cacheWriteTokens == 0 && capturedCacheWs > 0 {
				cacheWriteTokens = capturedCacheWs
			}
			// command-code@1.96.1: a refusal in either finishReason or
			// rawFinishReason wins over the other mapping.
			finishReason = commandCodeEventFinishReason(line, sawToolCall)
			pauseTurn = commandCodeIsPauseTurn(line)

		case "tool-result":
			// Server-executed tool result; skip as non-assistant content.
			continue

		case "provider-metadata":
			// readCacheWriteTokens1h — Anthropic 1h-cache write tokens.
			// consumeStream keeps the last reported value for this segment and
			// merges it into the segment usage.
			if tokens, ok := commandCodeCacheWrite1h(line); ok {
				cacheWrite1h = tokens
				cacheWrite1hSeen = true
			}
			continue

		case "cache-write-tokens":
			// 1.96.1 separately reports cache-write tokens; the CLI applies
			// them only when the finish event carried none.
			if captured := commandCodeCacheWriteTokens(line); captured > 0 {
				capturedCacheWs = captured
			}
			continue

		case "error":
			msg := parseCommandCodeStreamErrorMessage(line)
			return ccStreamSegment{}, fmt.Errorf("%s", msg)

		case "abort":
			abortErr = errStreamAborted

		default:
			// other non-content events — skip
		}
	}

	if errScan := scanner.Err(); errScan != nil {
		return ccStreamSegment{}, errScan
	}
	if abortErr != nil {
		return ccStreamSegment{}, abortErr
	}
	if !finished {
		log.Warnf("[commandcode] non-stream aggregate ended without finish event")
		finishReason = mapCommandCodeFinishReason("", sawToolCall)
	}

	detail := usage.Detail{
		InputTokens:         promptTokens,
		OutputTokens:        completionTokens,
		CachedTokens:        cachedTokens,
		CacheCreationTokens: cacheWriteTokens,
	}
	detail.TotalTokens = detail.InputTokens + detail.OutputTokens
	if detail.TotalTokens == 0 {
		detail.TotalTokens = promptTokens + completionTokens
	}
	if cacheWrite1hSeen {
		detail.CacheCreation1hTokens = &cacheWrite1h
	}

	return ccStreamSegment{
		text:         accText.String(),
		reasoning:    accReasoning.String(),
		toolCalls:    toolCalls,
		detail:       detail,
		finishReason: finishReason,
		pauseTurn:    pauseTurn,
	}, nil
}

// buildCCAggregatedOpenAIJSON assembles the merged segment parts into a
// single OpenAI chat-completion response for Execute's non-streaming path.
func buildCCAggregatedOpenAIJSON(text, reasoning string, toolCalls []map[string]any, detail usage.Detail, finishReason string) ([]byte, error) {
	message := map[string]any{
		"role":    "assistant",
		"content": text,
	}
	if reasoning != "" {
		message["reasoning_content"] = reasoning
	}
	if len(toolCalls) > 0 {
		message["tool_calls"] = toolCalls
	}

	resp := map[string]any{
		"id":      "chatcmpl-" + strings.ReplaceAll(uuid.New().String(), "-", ""),
		"object":  "chat.completion",
		"created": 0,
		"model":   "commandcode",
		"choices": []any{
			map[string]any{
				"index":         0,
				"message":       message,
				"finish_reason": finishReason,
			},
		},
	}
	if detail.TotalTokens > 0 || detail.InputTokens > 0 || detail.OutputTokens > 0 {
		resp["usage"] = map[string]any{
			"prompt_tokens":         detail.InputTokens,
			"completion_tokens":     detail.OutputTokens,
			"total_tokens":          detail.TotalTokens,
			"prompt_tokens_details": map[string]any{"cached_tokens": detail.CachedTokens},
		}
	}

	encoded, errMarshal := json.Marshal(resp)
	if errMarshal != nil {
		return nil, fmt.Errorf("commandcode: marshal aggregated response: %w", errMarshal)
	}
	return encoded, nil
}
