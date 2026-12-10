// Package registry provides model definitions and lookup helpers for various AI providers.
// Static model metadata is loaded from the embedded models.json file and can be refreshed from network.
package registry

import (
	"strings"

	"github.com/router-for-me/CLIProxyAPI/v8/internal/antigravitycatalog"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/modelcatalog"
)

const (
	codexBuiltinImage15ModelID         = "gpt-image-1.5"
	codexBuiltinImageModelID           = "gpt-image-2"
	codexBuiltinImage25FlareModelID    = "gpt-image-2.5-flare"
	codexBuiltinImage25SunburstModelID = "gpt-image-2.5-sunburst"
	codexBuiltinImage25ModelID         = "gpt-image-2.5"
	codexBuiltinImage26FlareModelID    = "gpt-image-2.6-flare"
	codexBuiltinImage26SunburstModelID = "gpt-image-2.6-sunburst"
	codexBuiltinImage26ModelID         = "gpt-image-2.6"
	xaiBuiltinImageModelID             = "grok-imagine-image"
	xaiBuiltinImageQualityModelID      = "grok-imagine-image-quality"
	xaiBuiltinImage20ModelID           = "grok-imagine-image-2.0"
	xaiBuiltinVideoModelID             = "grok-imagine-video"
	xaiBuiltinVideo15ModelID           = "grok-imagine-video-1.5"
	xaiBuiltinVideo15PreviewID         = "grok-imagine-video-1.5-preview"
	xaiBuiltinVideo15LiteModelID       = "grok-imagine-video-1.5-lite"
	xaiBuiltinSpeechModelID            = "grok-tts"
	xaiBuiltinSpeechVoiceModelID       = "grok-voice-tts-1.0"
)

// staticModelsJSON mirrors the top-level structure of models.json.
type staticModelsJSON struct {
	modelcatalog.CodexPlans[ModelInfo, *ModelInfo]
	Copilot     []*ModelInfo `json:"copilot"`
	Claude      []*ModelInfo `json:"claude"`
	Gemini      []*ModelInfo `json:"gemini"`
	Vertex      []*ModelInfo `json:"vertex"`
	GeminiCLI   []*ModelInfo `json:"gemini-cli"`
	AIStudio    []*ModelInfo `json:"aistudio"`
	Kimi        []*ModelInfo `json:"kimi"`
	Qoder       []*ModelInfo `json:"qoder"`
	Antigravity []*ModelInfo `json:"antigravity"`
	XAI         []*ModelInfo `json:"xai"`
	Devin       []*ModelInfo `json:"devin"`
	Meta        []*ModelInfo `json:"meta"`
	GoogleUltra []*ModelInfo `json:"google-ultra"`
}

// GetClaudeModels returns the standard Claude model definitions.
func GetClaudeModels() []*ModelInfo {
	return cloneModelInfos(getModels().Claude)
}

// GetCopilotModels returns the Copilot presets from the active model catalog.
func GetCopilotModels() []*ModelInfo {
	return cloneModelInfos(getModels().Copilot)
}

// GetGeminiModels returns the standard Gemini model definitions.
func GetGeminiModels() []*ModelInfo {
	return cloneModelInfos(getModels().Gemini)
}

// GetGeminiVertexModels returns Gemini model definitions for Vertex AI.
func GetGeminiVertexModels() []*ModelInfo {
	return cloneModelInfos(getModels().Vertex)
}

// GetGeminiCLIModels returns model definitions for the Gemini CLI.
func GetGeminiCLIModels() []*ModelInfo {
	return cloneModelInfos(getModels().GeminiCLI)
}

// GetAIStudioModels returns model definitions for AI Studio.
func GetAIStudioModels() []*ModelInfo {
	return cloneModelInfos(getModels().AIStudio)
}

// GetCodexFreeModels returns model definitions for the Codex free plan tier.
func GetCodexFreeModels() []*ModelInfo {
	return WithCodexBuiltins(cloneModelInfos(getModels().CodexFree))
}

// GetCodexTeamModels returns model definitions for the Codex team plan tier.
func GetCodexTeamModels() []*ModelInfo {
	return WithCodexBuiltins(cloneModelInfos(getModels().CodexTeam))
}

// GetCodexPlusModels returns model definitions for the Codex plus plan tier.
func GetCodexPlusModels() []*ModelInfo {
	return WithCodexBuiltins(cloneModelInfos(getModels().CodexPlus))
}

// GetCodexProModels returns model definitions for the Codex pro plan tier.
func GetCodexProModels() []*ModelInfo {
	return WithCodexBuiltins(cloneModelInfos(getModels().CodexPro))
}

// GetKimiModels returns the standard Kimi (Moonshot AI) model definitions.
func GetKimiModels() []*ModelInfo {
	return cloneModelInfos(getModels().Kimi)
}

// GetAntigravityModels returns the standard Antigravity model definitions.
func GetAntigravityModels() []*ModelInfo {
	return cloneModelInfos(getModels().Antigravity)
}

// AntigravityWebSearchModelFor returns the Antigravity model that should run a
// native web search request for modelID.
func AntigravityWebSearchModelFor(modelID string) string {
	modelID = normalizeAntigravityCapabilityModelID(modelID)
	if modelID == "" {
		return ""
	}
	for _, model := range GetGlobalRegistry().GetAvailableModelsByProvider("antigravity") {
		if model == nil {
			continue
		}
		currentModelID := normalizeAntigravityCapabilityModelID(model.ID)
		if currentModelID == "" {
			continue
		}
		if currentModelID == modelID {
			if model.SupportsWebSearch {
				return currentModelID
			}
			return ""
		}
	}
	return ""
}

// AntigravityStaticThinkingVariantSupportsWebSearch reports whether a grouped
// Antigravity thinking variant inherits native web search support from a
// static Antigravity model definition in the same thinking group.
// An explicit static native_capabilities.web_search=false on modelID vetoes
// inheritance.
func AntigravityStaticThinkingVariantSupportsWebSearch(group, modelID string, memberLevels ...string) bool {
	return antigravityStaticThinkingVariantSupportsWebSearch(getModels().Antigravity, group, modelID, memberLevels...)
}

func antigravityStaticThinkingVariantSupportsWebSearch(models []*ModelInfo, group, modelID string, memberLevels ...string) bool {
	group = normalizeAntigravityCapabilityModelID(group)
	modelID = normalizeAntigravityCapabilityModelID(modelID)
	if group == "" {
		return false
	}
	var allowedLevels map[string]struct{}
	if len(memberLevels) > 0 {
		allowedLevels = make(map[string]struct{}, len(memberLevels))
		for _, level := range memberLevels {
			if norm := strings.ToLower(strings.TrimSpace(level)); norm != "" {
				allowedLevels[norm] = struct{}{}
			}
		}
	}
	groupPrefix := group + "-"
	groupSupported := false
	for _, model := range models {
		if model == nil {
			continue
		}
		id := normalizeAntigravityCapabilityModelID(model.ID)
		if id == "" {
			continue
		}
		if modelID != "" && id == modelID {
			if model.NativeCapabilities != nil && model.NativeCapabilities.WebSearch != nil {
				return *model.NativeCapabilities.WebSearch
			}
			if model.SupportsWebSearch {
				return true
			}
		}
		if id != group {
			if !strings.HasPrefix(id, groupPrefix) {
				continue
			}
			suffix := id[len(groupPrefix):]
			if !isCanonicalAntigravityThinkingSuffix(suffix) {
				if _, listed := allowedLevels[suffix]; !listed {
					continue
				}
			}
		}
		if antigravityStaticModelAdvertisesWebSearch(model) {
			groupSupported = true
		}
	}
	return groupSupported
}

// AntigravityStaticCatalogVariantSupportsWebSearch reports whether a catalog
// Antigravity thinking variant ID (for example "gemini-4-neon-high") inherits
// native web search support from a static Antigravity model definition in the
// same thinking group.
func AntigravityStaticCatalogVariantSupportsWebSearch(modelID string) bool {
	return antigravityStaticCatalogVariantSupportsWebSearch(getModels().Antigravity, modelID)
}

func antigravityStaticCatalogVariantSupportsWebSearch(models []*ModelInfo, modelID string) bool {
	norm := normalizeAntigravityCapabilityModelID(modelID)
	if norm == "" {
		return false
	}
	sep := strings.LastIndexByte(norm, '-')
	if sep <= 0 || sep >= len(norm)-1 {
		return false
	}
	if !isCanonicalAntigravityThinkingSuffix(norm[sep+1:]) {
		return false
	}
	return antigravityStaticThinkingVariantSupportsWebSearch(models, norm[:sep], norm)
}

// AntigravityStaticModelOrVariantSupportsWebSearch reports whether modelID
// advertises native web search directly in the static Antigravity definitions
// or inherits it as a canonical thinking variant of a web-search-enabled group.
func AntigravityStaticModelOrVariantSupportsWebSearch(modelID string) bool {
	return antigravityStaticModelOrVariantSupportsWebSearch(getModels().Antigravity, modelID)
}

func antigravityStaticModelOrVariantSupportsWebSearch(models []*ModelInfo, modelID string) bool {
	norm := normalizeAntigravityCapabilityModelID(modelID)
	if norm == "" {
		return false
	}
	for _, model := range models {
		if model == nil {
			continue
		}
		if normalizeAntigravityCapabilityModelID(model.ID) == norm {
			return antigravityStaticModelAdvertisesWebSearch(model)
		}
	}
	return antigravityStaticCatalogVariantSupportsWebSearch(models, norm)
}

func isCanonicalAntigravityThinkingSuffix(suffix string) bool {
	return antigravitycatalog.ValidThinkingSuffix(suffix) &&
		antigravitycatalog.NormalizeThinkingLevelString(suffix) == suffix
}

func antigravityStaticModelAdvertisesWebSearch(model *ModelInfo) bool {
	if model == nil {
		return false
	}
	if model.NativeCapabilities != nil && model.NativeCapabilities.WebSearch != nil {
		return *model.NativeCapabilities.WebSearch
	}
	return model.SupportsWebSearch
}

// GetXAIModels returns the standard xAI Grok model definitions.
func GetXAIModels() []*ModelInfo {
	return WithXAIBuiltins(cloneModelInfos(getModels().XAI))
}

// WithCodexBuiltins injects hard-coded Codex-only model definitions that should
// not depend on remote models.json updates. Built-ins replace any matching IDs
// already present in the provided slice.
func WithCodexBuiltins(models []*ModelInfo) []*ModelInfo {
	return upsertModelInfos(models,
		codexBuiltinImage15ModelInfo(),
		codexBuiltinImageModelInfo(),
		codexBuiltinImage25FlareModelInfo(),
		codexBuiltinImage25SunburstModelInfo(),
		codexBuiltinImage25ModelInfo(),
		codexBuiltinImage26FlareModelInfo(),
		codexBuiltinImage26SunburstModelInfo(),
		codexBuiltinImage26ModelInfo(),
	)
}

// WithXAIBuiltins injects hard-coded xAI image, video, and speech model definitions
// that should not depend on remote models.json updates.
func WithXAIBuiltins(models []*ModelInfo) []*ModelInfo {
	return upsertModelInfos(models, xaiBuiltinImageModelInfo(), xaiBuiltinImageQualityModelInfo(), xaiBuiltinImage20ModelInfo(), xaiBuiltinVideoModelInfo(), xaiBuiltinVideo15ModelInfo(), xaiBuiltinVideo15PreviewModelInfo(), xaiBuiltinVideo15LiteModelInfo(), xaiBuiltinSpeechModelInfo(), xaiBuiltinSpeechVoiceModelInfo())
}

func normalizeAntigravityCapabilityModelID(modelID string) string {
	modelID = strings.ToLower(strings.TrimSpace(modelID))
	if open := strings.LastIndex(modelID, "("); open >= 0 && strings.HasSuffix(modelID, ")") {
		modelID = strings.TrimSpace(modelID[:open])
	}
	return modelID
}

func codexBuiltinImage15ModelInfo() *ModelInfo {
	return &ModelInfo{
		ID:          codexBuiltinImage15ModelID,
		Object:      "model",
		Created:     1704067200, // 2024-01-01
		OwnedBy:     "openai",
		Type:        "openai",
		DisplayName: "GPT Image 1.5",
		Version:     codexBuiltinImage15ModelID,
	}
}

func codexBuiltinImageModelInfo() *ModelInfo {
	return &ModelInfo{
		ID:          codexBuiltinImageModelID,
		Object:      "model",
		Created:     1704067200,
		OwnedBy:     "openai",
		Type:        "openai",
		DisplayName: "GPT Image 2",
		Version:     codexBuiltinImageModelID,
	}
}

func codexBuiltinImage25FlareModelInfo() *ModelInfo {
	return &ModelInfo{
		ID:          codexBuiltinImage25FlareModelID,
		Object:      "model",
		Created:     1704067200, // 2024-01-01
		OwnedBy:     "openai",
		Type:        "openai",
		DisplayName: "GPT Image 2.5 Flare",
		Version:     codexBuiltinImage25FlareModelID,
	}
}

func codexBuiltinImage25SunburstModelInfo() *ModelInfo {
	return &ModelInfo{
		ID:          codexBuiltinImage25SunburstModelID,
		Object:      "model",
		Created:     1704067200, // 2024-01-01
		OwnedBy:     "openai",
		Type:        "openai",
		DisplayName: "GPT Image 2.5 Sunburst",
		Version:     codexBuiltinImage25SunburstModelID,
	}
}

func codexBuiltinImage25ModelInfo() *ModelInfo {
	return &ModelInfo{
		ID:          codexBuiltinImage25ModelID,
		Object:      "model",
		Created:     1704067200, // 2024-01-01
		OwnedBy:     "openai",
		Type:        "openai",
		DisplayName: "GPT Image 2.5",
		Version:     codexBuiltinImage25ModelID,
	}
}

func codexBuiltinImage26FlareModelInfo() *ModelInfo {
	return &ModelInfo{
		ID:          codexBuiltinImage26FlareModelID,
		Object:      "model",
		Created:     1704067200, // 2024-01-01
		OwnedBy:     "openai",
		Type:        "openai",
		DisplayName: "GPT Image 2.6 Flare",
		Version:     codexBuiltinImage26FlareModelID,
	}
}

func codexBuiltinImage26SunburstModelInfo() *ModelInfo {
	return &ModelInfo{
		ID:          codexBuiltinImage26SunburstModelID,
		Object:      "model",
		Created:     1704067200, // 2024-01-01
		OwnedBy:     "openai",
		Type:        "openai",
		DisplayName: "GPT Image 2.6 Sunburst",
		Version:     codexBuiltinImage26SunburstModelID,
	}
}

func codexBuiltinImage26ModelInfo() *ModelInfo {
	return &ModelInfo{
		ID:          codexBuiltinImage26ModelID,
		Object:      "model",
		Created:     1704067200, // 2024-01-01
		OwnedBy:     "openai",
		Type:        "openai",
		DisplayName: "GPT Image 2.6",
		Version:     codexBuiltinImage26ModelID,
	}
}

func xaiBuiltinImageModelInfo() *ModelInfo {
	return &ModelInfo{
		ID:          xaiBuiltinImageModelID,
		Object:      "model",
		Created:     1735689600,
		OwnedBy:     "xai",
		Type:        "xai",
		DisplayName: "Grok Imagine Image",
		Name:        xaiBuiltinImageModelID,
		Description: "xAI Grok image generation model.",
	}
}

func xaiBuiltinImageQualityModelInfo() *ModelInfo {
	return &ModelInfo{
		ID:          xaiBuiltinImageQualityModelID,
		Object:      "model",
		Created:     1735689600,
		OwnedBy:     "xai",
		Type:        "xai",
		DisplayName: "Grok Imagine Image Quality",
		Name:        xaiBuiltinImageQualityModelID,
		Description: "xAI Grok higher-fidelity image generation model.",
	}
}

func xaiBuiltinImage20ModelInfo() *ModelInfo {
	return &ModelInfo{
		ID:          xaiBuiltinImage20ModelID,
		Object:      "model",
		Created:     1786060800, // 2026-08-07
		OwnedBy:     "xai",
		Type:        "xai",
		DisplayName: "Grok Imagine Image 2.0",
		Name:        xaiBuiltinImage20ModelID,
		Description: "xAI Grok image generation model.",
	}
}

func xaiBuiltinVideoModelInfo() *ModelInfo {
	return &ModelInfo{
		ID:          xaiBuiltinVideoModelID,
		Object:      "model",
		Created:     1735689600,
		OwnedBy:     "xai",
		Type:        "xai",
		DisplayName: "Grok Imagine Video",
		Name:        xaiBuiltinVideoModelID,
		Description: "xAI Grok video generation model.",
	}
}

func xaiBuiltinVideo15ModelInfo() *ModelInfo {
	return &ModelInfo{
		ID:          xaiBuiltinVideo15ModelID,
		Object:      "model",
		Created:     1735689600, // 2025-01-01
		OwnedBy:     "xai",
		Type:        "xai",
		DisplayName: "Grok Imagine Video 1.5",
		Name:        xaiBuiltinVideo15ModelID,
		Description: "xAI Grok video generation model.",
	}
}

func xaiBuiltinVideo15PreviewModelInfo() *ModelInfo {
	return &ModelInfo{
		ID:          xaiBuiltinVideo15PreviewID,
		Object:      "model",
		Created:     1735689600,
		OwnedBy:     "xai",
		Type:        "xai",
		DisplayName: "Grok Imagine Video 1.5 Preview",
		Name:        xaiBuiltinVideo15PreviewID,
		Description: "Compatibility alias for the xAI Grok video generation model.",
	}
}

func xaiBuiltinVideo15LiteModelInfo() *ModelInfo {
	return &ModelInfo{
		ID:                        xaiBuiltinVideo15LiteModelID,
		Object:                    "model",
		Created:                   1787702400, // 2026-08-26
		OwnedBy:                   "xai",
		Type:                      "xai",
		DisplayName:               "Grok Imagine Video 1.5 Lite",
		Name:                      xaiBuiltinVideo15LiteModelID,
		Description:               "xAI Grok Imagine Video 1.5 Lite supports text-to-video and image-to-video generation. Output pricing per second: $0.02 at 480p, $0.03 at 720p, and $0.14 at 1080p.",
		SupportedInputModalities:  []string{"text", "image"},
		SupportedOutputModalities: []string{"video"},
	}
}

func xaiBuiltinSpeechModelInfo() *ModelInfo {
	return &ModelInfo{
		ID:          xaiBuiltinSpeechModelID,
		Object:      "model",
		Created:     1773619200, // 2026-03-16
		OwnedBy:     "xai",
		Type:        "xai",
		DisplayName: "Grok TTS",
		Name:        xaiBuiltinSpeechModelID,
		Description: "xAI Grok unary text-to-speech model.",
	}
}

func xaiBuiltinSpeechVoiceModelInfo() *ModelInfo {
	return &ModelInfo{
		ID:          xaiBuiltinSpeechVoiceModelID,
		Object:      "model",
		Created:     1773619200, // 2026-03-16
		OwnedBy:     "xai",
		Type:        "xai",
		DisplayName: "Grok Voice TTS 1.0",
		Name:        xaiBuiltinSpeechVoiceModelID,
		Description: "xAI Grok unary text-to-speech model.",
	}
}

func upsertModelInfos(models []*ModelInfo, extras ...*ModelInfo) []*ModelInfo {
	if len(extras) == 0 {
		return models
	}

	extraIDs := make(map[string]struct{}, len(extras))
	extraList := make([]*ModelInfo, 0, len(extras))
	for _, extra := range extras {
		if extra == nil {
			continue
		}
		id := strings.TrimSpace(extra.ID)
		if id == "" {
			continue
		}
		key := strings.ToLower(id)
		if _, exists := extraIDs[key]; exists {
			continue
		}
		extraIDs[key] = struct{}{}
		extraList = append(extraList, cloneModelInfo(extra))
	}

	if len(extraList) == 0 {
		return models
	}

	filtered := make([]*ModelInfo, 0, len(models)+len(extraList))
	for _, model := range models {
		if model == nil {
			continue
		}
		id := strings.TrimSpace(model.ID)
		if id == "" {
			continue
		}
		if _, exists := extraIDs[strings.ToLower(id)]; exists {
			continue
		}
		filtered = append(filtered, model)
	}

	filtered = append(filtered, extraList...)
	return filtered
}

// GetCommandCodeModels returns the available model definitions for Command Code.
// Synced from the command-code@1.96.1 (npm) embedded model catalog, refreshed
// against the CLI's remote effective catalog (catalogVersion a11fb20f…,
// fetched 2026-12-10): the remote catalog adds meta/muse-ember-1.1,
// meta/muse-ember-1.1:free and subquadratic/subq-savant-1.4:free and hides
// stealth/tinsel-alpha:free. The generated knowledge reference
// dist/bundled/command-code-knowledge/reference/models.md predates the
// remote additions.
//
// IDs are the CLI canonical wire form used in /v1/generate params.model:
// bare Anthropic/OpenAI names (claude-*, gpt-*), org/name for gateway models.
// Hidden catalog entries (MiniMaxAI/MiniMax-M3-Free, minimax/minimax-m3-free,
// minimax/minimax-m3.1-flash:free, minimax/minimax-m2.7-free,
// meituan/LongCat-2.0:free, tencent/Hy3, inclusionai/ling-3.1-flash:free,
// inclusionai/ling-3.1-flash-1019:free, ornith/ornith-1.5-122b:free,
// xiaomi/mimo-v2.5, xiaomi/mimo-v2.5-pro, poolside/laguna-s-2.1-free,
// reflection/beam:free, stepfun/Step-5-Preview,
// thinkingmachines/inkling-2-small:free, recursive/flint-v1.0:free, the
// retired stealth preview models stealth/space-bunny-alpha,
// stealth/pixel-canary, stealth/crouton-alpha, and stealth/tinsel-alpha:free
// (hidden by the remote effective catalog) are omitted.
func GetCommandCodeModels() []*ModelInfo {
	now := int64(1732752000)
	ep := []string{"/chat/completions", "/responses"}
	cc := func(id, display, desc string, ctxLen int) *ModelInfo {
		return &ModelInfo{
			ID: id, Object: "model", Created: now,
			OwnedBy: "commandcode", Type: "commandcode",
			DisplayName: display, Description: desc,
			ContextLength: ctxLen, SupportedEndpoints: ep,
		}
	}
	// ccCapped is cc for the catalog entries that advertise maxOutputTokens:
	// the CLI clamps the request's max_tokens to that value before posting to
	// /v1/generate, so the proxy advertises the same ceiling.
	ccCapped := func(id, display, desc string, ctxLen, maxOut int) *ModelInfo {
		info := cc(id, display, desc, ctxLen)
		info.MaxCompletionTokens = maxOut
		return info
	}
	return []*ModelInfo{
		// ── Premium models (Anthropic) — canonical bare ids ──
		cc("claude-sonnet-5-5", "Claude Sonnet 5.5", "Anthropic Claude Sonnet 5.5 via Command Code", 1000000),
		cc("claude-sonnet-5", "Claude Sonnet 5", "Anthropic Claude Sonnet 5 via Command Code", 1000000),
		cc("claude-sonnet-4-6", "Claude Sonnet 4.6", "Anthropic Claude Sonnet 4.6 via Command Code", 1000000),
		cc("claude-fable-5-2", "Claude Fable 5.2", "Anthropic Claude Fable 5.2 via Command Code", 1000000),
		cc("claude-fable-5-1", "Claude Fable 5.1", "Anthropic Claude Fable 5.1 via Command Code", 1000000),
		cc("claude-fable-5", "Claude Fable 5", "Anthropic Claude Fable 5 via Command Code", 1000000),
		cc("claude-opus-5-5", "Claude Opus 5.5", "Anthropic Claude Opus 5.5 via Command Code", 1000000),
		cc("claude-opus-5", "Claude Opus 5", "Anthropic Claude Opus 5 via Command Code", 1000000),
		cc("claude-opus-4-8", "Claude Opus 4.8", "Anthropic Claude Opus 4.8 via Command Code", 1000000),
		cc("claude-opus-4-7", "Claude Opus 4.7", "Anthropic Claude Opus 4.7 via Command Code", 1000000),
		cc("claude-haiku-5-5", "Claude Haiku 5.5", "Anthropic Claude Haiku 5.5 via Command Code", 1000000),
		cc("claude-haiku-4-5-20251001", "Claude Haiku 4.5", "Anthropic Claude Haiku 4.5 via Command Code", 200000),
		// ── Premium models (OpenAI) ──
		cc("gpt-6-astra", "GPT-6 Astra", "OpenAI GPT-6 Astra via Command Code", 1050000),
		cc("gpt-6.2-astra", "GPT-6.2 Astra", "OpenAI GPT-6.2 Astra via Command Code", 1050000),
		cc("gpt-6.2-sol", "GPT-6.2 Sol", "OpenAI GPT-6.2 Sol via Command Code", 1050000),
		cc("gpt-6.1-sol", "GPT-6.1 Sol", "OpenAI GPT-6.1 Sol via Command Code", 1050000),
		cc("gpt-6.1-terra", "GPT-6.1 Terra", "OpenAI GPT-6.1 Terra via Command Code", 1050000),
		cc("gpt-6-sol", "GPT-6 Sol", "OpenAI GPT-6 Sol via Command Code", 1050000),
		cc("gpt-6-luna", "GPT-6 Luna", "OpenAI GPT-6 Luna via Command Code", 1050000),
		cc("gpt-5.6-sol", "GPT-5.6 Sol", "OpenAI GPT-5.6 Sol via Command Code", 1050000),
		cc("gpt-5.6-terra", "GPT-5.6 Terra", "OpenAI GPT-5.6 Terra via Command Code", 1050000),
		cc("gpt-5.6-luna", "GPT-5.6 Luna", "OpenAI GPT-5.6 Luna via Command Code", 1050000),
		cc("gpt-5.5", "GPT-5.5", "OpenAI GPT-5.5 via Command Code", 400000),
		cc("gpt-5.4", "GPT-5.4", "OpenAI GPT-5.4 via Command Code", 400000),
		cc("gpt-5.3-codex", "GPT-5.3 Codex", "OpenAI GPT-5.3 Codex via Command Code", 400000),
		cc("gpt-5.4-mini", "GPT-5.4 Mini", "OpenAI GPT-5.4 Mini via Command Code", 400000),
		// ── Open-source / gateway models ──
		cc("deepseek/deepseek-v4-pro", "DeepSeek V4 Pro", "DeepSeek V4 Pro via Command Code", 1000000),
		cc("deepseek/deepseek-v4-flash", "DeepSeek V4 Flash", "DeepSeek V4 Flash via Command Code", 1000000),
		cc("deepseek/deepseek-v4-flash-vision-exp", "DeepSeek V4 Flash Vision (exp)", "DeepSeek V4 Flash Vision (exp) via Command Code", 1000000),
		cc("deepseek/deepseek-v4-flash-fast", "DeepSeek V4 Flash Fast", "DeepSeek V4 Flash Fast via Command Code", 1000000),
		cc("deepseek/deepseek-v4.1-flash", "DeepSeek V4.1 Flash", "DeepSeek V4.1 Flash via Command Code", 1000000),
		cc("deepseek/deepseek-v4.1-flash-fast", "DeepSeek V4.1 Flash Fast", "DeepSeek V4.1 Flash Fast via Command Code", 1000000),
		cc("deepseek/deepseek-v4.1-flash-ultrafast", "DeepSeek V4.1 Flash Ultrafast", "DeepSeek V4.1 Flash Ultrafast via Command Code", 1048576),
		cc("moonshotai/Kimi-K3.1-Pro", "Kimi K3.1 Pro", "Moonshot Kimi K3.1 Pro via Command Code", 1048576),
		cc("moonshotai/Kimi-K3", "Kimi K3", "Moonshot Kimi K3 via Command Code", 1000000),
		cc("moonshotai/Kimi-K2.7-Code", "Kimi K2.7 Code", "Moonshot Kimi K2.7 Code via Command Code", 256000),
		cc("moonshotai/Kimi-K2.7-Code-Highspeed", "Kimi K2.7 Code HighSpeed", "Moonshot Kimi K2.7 Code HighSpeed via Command Code", 262000),
		cc("moonshotai/Kimi-K2.6", "Kimi K2.6", "Moonshot Kimi K2.6 via Command Code", 256000),
		cc("moonshotai/Kimi-K2.5", "Kimi K2.5", "Moonshot Kimi K2.5 via Command Code", 256000),
		ccCapped("z-ai/glm-5.3-flash", "GLM-5.3 Flash", "Zhipu GLM-5.3 Flash via Command Code", 1048576, 131072),
		ccCapped("z-ai/glm-5.3-flashx", "GLM-5.3 FlashX", "Zhipu GLM-5.3 FlashX via Command Code", 1000000, 131072),
		ccCapped("zai-org/GLM-5.4", "GLM-5.4", "Zhipu GLM-5.4 via Command Code", 1000000, 128000),
		cc("zai-org/GLM-5.3", "GLM-5.3", "Zhipu GLM-5.3 via Command Code", 1000000),
		cc("zai-org/GLM-5.2", "GLM-5.2", "Zhipu GLM-5.2 via Command Code", 1000000),
		cc("zai-org/GLM-5.2-Fast", "GLM-5.2 Fast", "Zhipu GLM-5.2 Fast via Command Code", 1000000),
		cc("zai-org/GLM-5.1", "GLM-5.1", "Zhipu GLM-5.1 via Command Code", 200000),
		cc("zai-org/GLM-5", "GLM-5", "Zhipu GLM-5 via Command Code", 200000),
		cc("MiniMaxAI/MiniMax-M3", "MiniMax M3", "MiniMax M3 via Command Code", 1000000),
		cc("MiniMaxAI/MiniMax-M2.7", "MiniMax M2.7", "MiniMax M2.7 via Command Code", 200000),
		cc("MiniMaxAI/MiniMax-M2.5", "MiniMax M2.5", "MiniMax M2.5 via Command Code", 200000),
		cc("minimax/minimax-m4", "MiniMax M4", "MiniMax M4 via Command Code", 1000000),
		cc("minimax/minimax-m3.1-flash", "MiniMax M3.1 Flash", "MiniMax M3.1 Flash via Command Code", 1000000),
		cc("xiaomi/mimo-v2.6-pro", "MiMo V2.6 Pro", "Xiaomi MiMo V2.6 Pro via Command Code", 1048576),
		cc("xiaomi/mimo-v2.6-pro-ultraspeed", "MiMo V2.6 Pro UltraSpeed", "Xiaomi MiMo V2.6 Pro UltraSpeed via Command Code", 1048576),
		cc("xiaomi/mimo-v2.6-flash", "MiMo V2.6 Flash", "Xiaomi MiMo V2.6 Flash via Command Code", 1048576),
		cc("ornith/ornith-1.5-122b", "Ornith 1.5 122B", "Ornith 1.5 122B via Command Code", 262144),
		cc("Qwen/Qwen4-Max", "Qwen 4 Max", "Qwen 4 Max via Command Code", 1000000),
		cc("Qwen/Qwen3.6-Max-Preview", "Qwen 3.6 Max Preview", "Qwen 3.6 Max Preview via Command Code", 200000),
		cc("Qwen/Qwen3.6-Plus", "Qwen 3.6 Plus", "Qwen 3.6 Plus via Command Code", 200000),
		ccCapped("Qwen/Qwen3.8-Omni-Flash", "Qwen 3.8 Omni Flash", "Qwen 3.8 Omni Flash via Command Code", 1000000, 131072),
		ccCapped("Qwen/Qwen3.8-Max-Prime", "Qwen 3.8 Max Prime", "Qwen 3.8 Max Prime via Command Code", 1000000, 131072),
		cc("Qwen/Qwen3.8-Max-0902", "Qwen 3.8 Max 0902", "Qwen 3.8 Max 0902 via Command Code", 1000000),
		cc("Qwen/Qwen3.8-Max", "Qwen 3.8 Max", "Qwen 3.8 Max via Command Code", 1000000),
		ccCapped("Qwen/Qwen3.8-27B", "Qwen 3.8 27B", "Qwen 3.8 27B via Command Code", 262144, 32768),
		cc("Qwen/Qwen3.8-Flash", "Qwen 3.8 Flash", "Qwen 3.8 Flash via Command Code", 1000000),
		cc("Qwen/Qwen3.7-Max", "Qwen 3.7 Max", "Qwen 3.7 Max via Command Code", 1000000),
		cc("Qwen/Qwen3.7-Plus", "Qwen 3.7 Plus", "Qwen 3.7 Plus via Command Code", 1000000),
		cc("Qwen/Qwen3.7-Flash", "Qwen 3.7 Flash", "Qwen 3.7 Flash via Command Code", 1000000),
		cc("meituan/LongCat-2.0", "LongCat 2.0", "Meituan LongCat 2.0 via Command Code", 1048576),
		cc("stepfun/Step-5", "Step 5", "StepFun Step 5 via Command Code", 1000000),
		cc("stepfun/Step-3.7-Flash", "Step 3.7 Flash", "StepFun Step 3.7 Flash via Command Code", 256000),
		cc("stepfun/Step-3.5-Flash", "Step 3.5 Flash", "StepFun Step 3.5 Flash via Command Code", 262144),
		cc("tencent/hy4", "Tencent Hy4", "Tencent Hy4 via Command Code", 1024000),
		cc("tencent/hy4-flash", "Tencent Hy4 Flash", "Tencent Hy4 Flash via Command Code", 1024000),
		cc("tencent/hy4-preview", "Tencent Hy4 Preview", "Tencent Hy4 Preview via Command Code", 1048576),
		cc("tencent/hy3-paid", "Tencent Hy3", "Tencent Hy3 via Command Code", 262144),
		// ── Google ──
		// The stealth preview models the CLI used to expose alongside these
		// (space-bunny-alpha, pixel-canary, crouton-alpha) are hidden.
		// cat-jam was dropped in 1.88.0; beam and laguna were hidden in 1.89.x.
		// glyph-cluster remains, joined in 1.96.1 by crux-alpha (tinsel-alpha
		// was hidden again by the remote effective catalog).
		cc("google/gemini-4-carbon", "Gemini 4 Carbon", "Google Gemini 4 Carbon via Command Code", 1000000),
		cc("google/gemini-4-neon", "Gemini 4 Neon", "Google Gemini 4 Neon via Command Code", 1000000),
		cc("google/gemini-4-argon", "Gemini 4 Argon", "Google Gemini 4 Argon via Command Code", 1000000),
		cc("google/gemini-3.8-flash", "Gemini 3.8 Flash", "Google Gemini 3.8 Flash via Command Code", 1000000),
		cc("google/gemini-3.7-flash", "Gemini 3.7 Flash", "Google Gemini 3.7 Flash via Command Code", 1048576),
		cc("google/gemini-3.6-flash", "Gemini 3.6 Flash", "Google Gemini 3.6 Flash via Command Code", 1000000),
		cc("google/gemini-3.5-flash", "Gemini 3.5 Flash", "Google Gemini 3.5 Flash via Command Code", 1000000),
		cc("google/gemini-3.5-flash-lite", "Gemini 3.5 Flash Lite", "Google Gemini 3.5 Flash Lite via Command Code", 1000000),
		cc("google/gemini-3.1-flash-lite", "Gemini 3.1 Flash Lite", "Google Gemini 3.1 Flash Lite via Command Code", 1000000),
		cc("sakana/fugu-ultra", "Fugu Ultra", "Sakana Fugu Ultra via Command Code", 1000000),
		cc("nvidia/nemotron-3-ultra-550b-a55b", "Nemotron 3 Ultra", "NVIDIA Nemotron 3 Ultra via Command Code", 1000000),
		cc("nvidia/nemotron-3.5-super-vl", "Nemotron 3.5 Super VL", "NVIDIA Nemotron 3.5 Super VL via Command Code", 262144),
		cc("thinkingmachines/inkling", "Inkling", "Thinking Machines Inkling via Command Code", 256000),
		cc("thinkingmachines/inkling-small", "Inkling Small", "Thinking Machines Inkling Small via Command Code", 1000000),
		cc("thinkingmachines/inkling-2-mini", "Inkling 2 Mini", "Thinking Machines Inkling 2 Mini via Command Code", 1048576),
		ccCapped("thinkingmachines/inkling-2-small", "Inkling 2 Small", "Thinking Machines Inkling 2 Small via Command Code", 1000000, 128000),
		cc("recursive/flint-v1.1:free", "Flint 1.1", "Recursive Flint 1.1 (free) via Command Code", 262144),
		ccCapped("reflection/beam-contributor:free", "Beam 1.0 Contributor", "Reflection Beam 1.0 Contributor (free) via Command Code", 1048576, 131072),
		ccCapped("mistral/mistral-large-4", "Mistral Large 4", "Mistral Large 4 via Command Code", 524288, 262144),
		// Ling 3.0 and the free Ling 3.1 variants are hidden; Ling 3.1 Flash
		// and Ling 3.1 Flash 1019 are paid Go-plan models.
		ccCapped("inclusionai/ling-3.1-flash", "Ling 3.1 Flash", "InclusionAI Ling 3.1 Flash via Command Code", 262144, 32768),
		ccCapped("inclusionai/ling-3.1-flash-1019", "Ling 3.1 Flash 1019", "InclusionAI Ling 3.1 Flash 1019 via Command Code", 1000000, 262144),
		ccCapped("stealth/glyph-cluster:free", "Glyph Cluster", "Stealth Glyph Cluster (free) via Command Code", 256000, 256000),
		cc("stealth/crux-alpha:free", "Crux Alpha", "Stealth Crux Alpha (free) via Command Code", 1048576),
		cc("meta/muse-spark-1.1", "Muse Spark 1.1", "Meta Muse Spark 1.1 via Command Code", 1048576),
		cc("meta/muse-spark-1.2", "Muse Spark 1.2", "Meta Muse Spark 1.2 via Command Code", 1048576),
		cc("meta/muse-spark-1.2-contributor", "Muse Spark 1.2 Contributor", "Meta Muse Spark 1.2 Contributor via Command Code", 1048576),
		cc("meta/muse-spark-1.3", "Muse Spark 1.3", "Meta Muse Spark 1.3 via Command Code", 1048576),
		cc("meta/muse-spark-1.3-contributor", "Muse Spark 1.3 Contributor", "Meta Muse Spark 1.3 Contributor via Command Code", 1048576),
		cc("meta/muse-spark-open", "Muse Spark Open", "Meta Muse Spark Open via Command Code", 1048576),
		cc("meta/muse-wonder-1.0", "Muse Wonder", "Meta Muse Wonder via Command Code", 1048576),
		cc("meta/muse-ember", "Muse Ember", "Meta Muse Ember via Command Code", 1048576),
		cc("meta/muse-ember-1.1", "Muse Ember 1.1", "Meta Muse Ember 1.1 via Command Code", 1048576),
		cc("meta/muse-ember-1.1:free", "Muse Ember 1.1", "Meta Muse Ember 1.1 (free) via Command Code", 1048576),
		cc("xai/grok-4.5", "Grok 4.5", "xAI Grok 4.5 via Command Code", 500000),
		cc("xai/grok-4.6", "Grok 4.6", "xAI Grok 4.6 via Command Code", 500000),
		cc("xai/grok-4.7", "Grok 4.7", "xAI Grok 4.7 via Command Code", 500000),
		ccCapped("amazon/ergo-1.0", "Ergo 1.0", "Amazon Ergo 1.0 via Command Code", 1048576, 131072),
		cc("subquadratic/subq-savant-1.4", "SubQ Savant 1.4", "Subquadratic SubQ Savant 1.4 via Command Code", 4194304),
		cc("subquadratic/subq-savant-1.4:free", "SubQ Savant 1.4", "Subquadratic SubQ Savant 1.4 (free) via Command Code", 4194304),
	}
}

// cloneModelInfos returns a shallow copy of the slice with each element deep-cloned.
func cloneModelInfos(models []*ModelInfo) []*ModelInfo {
	if len(models) == 0 {
		return nil
	}
	out := make([]*ModelInfo, len(models))
	for i, m := range models {
		out[i] = cloneModelInfo(m)
	}
	return out
}

// GetStaticModelDefinitionsByChannel returns static model definitions for a given channel/provider.
// It returns nil when the channel is unknown.
//
// Supported channels:
//   - claude
//   - gemini
//   - gemini-interactions
//   - vertex
//   - gemini-cli
//   - aistudio
//   - codex
//   - kimi
//   - antigravity
//   - xai
//   - devin
//   - copilot
//   - meta
func GetStaticModelDefinitionsByChannel(channel string) []*ModelInfo {
	return cloneModelInfos(staticModelDefinitionsByChannel(strings.ToLower(strings.TrimSpace(channel))))
}

// staticModelDefinitionsByChannel returns read-only catalog entries for a normalized channel.
func staticModelDefinitionsByChannel(channel string) []*ModelInfo {
	data := getModels()
	if data == nil {
		data = &staticModelsJSON{}
	}
	switch channel {
	case "claude":
		return data.Claude
	case "gemini", "gemini-interactions":
		return data.Gemini
	case "vertex":
		return data.Vertex
	case "gemini-cli":
		return GetGeminiCLIModels()
	case "aistudio":
		return data.AIStudio
	case "codex":
		return WithCodexBuiltins(data.CodexPro)
	case "kimi", "kimi-ai", "kimi.ai", "kimi.com":
		return data.Kimi
	case "github-copilot":
		return GetGitHubCopilotModels()
	case "kiro":
		return GetKiroModels()
	case "kilo":
		return GetKiloModels()
	case "amazonq":
		return GetAmazonQModels()
	case "antigravity":
		return data.Antigravity
	case "xai", "x-ai", "grok":
		return WithXAIBuiltins(data.XAI)
	case "copilot":
		return data.Copilot
	case "devin":
		return devinModelDefinitions()
	case "meta", "muse":
		return data.Meta
	case "qoder":
		return GetQoderModels()
	case "google-ultra":
		return GetGoogleUltraModels()
	case "commandcode":
		return GetCommandCodeModels()
	default:
		return nil
	}
}

// GetCursorModels returns the fallback Cursor model definitions.
func GetCursorModels() []*ModelInfo {
	return []*ModelInfo{
		{ID: "composer-2", Object: "model", OwnedBy: "cursor", Type: "cursor", DisplayName: "Composer 2", ContextLength: 200000, MaxCompletionTokens: 64000, Thinking: &ThinkingSupport{Max: 50000, DynamicAllowed: true}},
		{ID: "claude-4-sonnet", Object: "model", OwnedBy: "cursor", Type: "cursor", DisplayName: "Claude 4 Sonnet", ContextLength: 200000, MaxCompletionTokens: 64000, Thinking: &ThinkingSupport{Max: 50000, DynamicAllowed: true}},
		{ID: "claude-3.5-sonnet", Object: "model", OwnedBy: "cursor", Type: "cursor", DisplayName: "Claude 3.5 Sonnet", ContextLength: 200000, MaxCompletionTokens: 8192},
		{ID: "gpt-4o", Object: "model", OwnedBy: "cursor", Type: "cursor", DisplayName: "GPT-4o", ContextLength: 128000, MaxCompletionTokens: 16384},
		{ID: "cursor-small", Object: "model", OwnedBy: "cursor", Type: "cursor", DisplayName: "Cursor Small", ContextLength: 200000, MaxCompletionTokens: 64000},
		{ID: "gemini-2.5-pro", Object: "model", OwnedBy: "cursor", Type: "cursor", DisplayName: "Gemini 2.5 Pro", ContextLength: 1000000, MaxCompletionTokens: 65536, Thinking: &ThinkingSupport{Max: 50000, DynamicAllowed: true}},
	}
}

// LookupStaticModelInfoByChannel searches one provider-specific static section.
// A channel-qualified query can also match a bare catalog ID.
// It does not fall back across providers, so callers can preserve provenance.
func LookupStaticModelInfoByChannel(modelID, channel string) *ModelInfo {
	modelID = strings.TrimSpace(modelID)
	if modelID == "" {
		return nil
	}
	channel = strings.ToLower(strings.TrimSpace(channel))
	models := staticModelDefinitionsByChannel(channel)
	if model := findStaticModel(models, modelID); model != nil {
		return cloneModelInfo(model)
	}
	if prefix, nativeID, qualified := strings.Cut(modelID, "/"); qualified && nativeID != "" && strings.EqualFold(prefix, channel) {
		model := findStaticModel(models, nativeID)
		if lowerID := strings.ToLower(nativeID); model == nil && lowerID != nativeID {
			model = findStaticModel(models, lowerID)
		}
		if model != nil {
			info := cloneModelInfo(model)
			info.ID = channel + "/" + info.ID
			return info
		}
	}
	if channel == "claude" {
		for _, familyID := range claudeFamilyModelIDs(modelID) {
			if model := findStaticModel(models, familyID); model != nil {
				return cloneModelInfo(model)
			}
		}
	}
	return nil
}

// GetMetaModels returns the standard Meta Muse model definitions.
func GetMetaModels() []*ModelInfo {
	return cloneModelInfos(getModels().Meta)
}

// GetGoogleUltraModels returns the Google AI Ultra plan release model definitions.
// Plan tokens cannot call models.list; if a remote models.json omits google-ultra,
// this falls back to the built-in release catalog.
func GetGoogleUltraModels() []*ModelInfo {
	if models := getModels().GoogleUltra; len(models) > 0 {
		return cloneModelInfos(models)
	}
	return defaultGoogleUltraModels()
}

func defaultGoogleUltraModels() []*ModelInfo {
	return []*ModelInfo{
		{
			ID:                  "gemini-4-hydrogen",
			Object:              "model",
			OwnedBy:             "google",
			Type:                "google-ultra",
			DisplayName:         "Gemini 4 Hydrogen",
			Name:                "models/gemini-4-hydrogen",
			Version:             "4.0",
			Description:         "Gemini 4 Hydrogen (Google AI Ultra plan)",
			ContextLength:       1048576,
			InputTokenLimit:     1048576,
			OutputTokenLimit:    65536,
			MaxCompletionTokens: 65536,
			Thinking: &ThinkingSupport{
				Min:            128,
				Max:            65535,
				DynamicAllowed: true,
				Levels:         []string{"low", "medium", "high", "xhigh"},
			},
			SupportedInputModalities:  []string{"text", "image", "audio", "video"},
			SupportedOutputModalities: []string{"text"},
		},
		{
			ID:                  "gemini-4-neon",
			Object:              "model",
			OwnedBy:             "google",
			Type:                "google-ultra",
			DisplayName:         "Gemini 4 Neon",
			Name:                "models/gemini-4-neon",
			Version:             "4.0",
			Description:         "Gemini 4 Neon (Google AI Ultra plan)",
			ContextLength:       1048576,
			InputTokenLimit:     1048576,
			OutputTokenLimit:    65536,
			MaxCompletionTokens: 65536,
			Thinking: &ThinkingSupport{
				Min:            128,
				Max:            65535,
				DynamicAllowed: true,
				Levels:         []string{"low", "medium", "high", "xhigh"},
			},
			SupportedInputModalities:  []string{"text", "image", "audio", "video"},
			SupportedOutputModalities: []string{"text"},
		},
		{
			ID:                  "gemini-4-carbon",
			Object:              "model",
			OwnedBy:             "google",
			Type:                "google-ultra",
			DisplayName:         "Gemini 4 Carbon",
			Name:                "models/gemini-4-carbon",
			Version:             "4.0",
			Description:         "Gemini 4 Carbon (Google AI Ultra plan)",
			ContextLength:       1048576,
			InputTokenLimit:     1048576,
			OutputTokenLimit:    65536,
			MaxCompletionTokens: 65536,
			Thinking: &ThinkingSupport{
				Min:            128,
				Max:            65535,
				DynamicAllowed: true,
				Levels:         []string{"low", "medium", "high"},
			},
			SupportedInputModalities:  []string{"text", "image", "audio", "video"},
			SupportedOutputModalities: []string{"text"},
		},
		{
			ID:                  "gemini-3.5-flash-lite",
			Object:              "model",
			OwnedBy:             "google",
			Type:                "google-ultra",
			DisplayName:         "Gemini 3.5 Flash Lite",
			Name:                "models/gemini-3.5-flash-lite",
			Version:             "3.5",
			Description:         "Gemini 3.5 Flash Lite (Google AI Ultra plan)",
			ContextLength:       1048576,
			InputTokenLimit:     1048576,
			OutputTokenLimit:    65536,
			MaxCompletionTokens: 65536,
			Thinking: &ThinkingSupport{
				Min:            128,
				Max:            32768,
				DynamicAllowed: true,
				Levels:         []string{"minimal", "low", "medium", "high"},
			},
			SupportedInputModalities:  []string{"text", "image", "audio", "video"},
			SupportedOutputModalities: []string{"text"},
		},
		{
			ID:                  "gemini-flash-lite-latest",
			Object:              "model",
			OwnedBy:             "google",
			Type:                "google-ultra",
			DisplayName:         "Gemini Flash-Lite Latest",
			Name:                "models/gemini-flash-lite-latest",
			Version:             "3.5",
			Description:         "Gemini Flash-Lite Latest (Google AI Ultra plan)",
			ContextLength:       1048576,
			InputTokenLimit:     1048576,
			OutputTokenLimit:    65536,
			MaxCompletionTokens: 65536,
			Thinking: &ThinkingSupport{
				Min:            128,
				Max:            32768,
				DynamicAllowed: true,
				Levels:         []string{"minimal", "low", "medium", "high"},
			},
			SupportedInputModalities:  []string{"text", "image", "audio", "video"},
			SupportedOutputModalities: []string{"text"},
		},
	}
}

// LookupStaticModelInfo searches all static model definitions for a model by ID.
// Returns nil if no matching model is found.
func LookupStaticModelInfo(modelID string) *ModelInfo {
	return lookupStaticModelInfo(modelID, devinModelDefinitions())
}

func lookupStaticModelInfo(modelID string, additionalCatalog []*ModelInfo) *ModelInfo {
	modelID = strings.TrimSpace(modelID)
	if modelID == "" {
		return nil
	}
	if channel, _, qualified := strings.Cut(modelID, "/"); qualified {
		if info := LookupStaticModelInfoByChannel(modelID, channel); info != nil {
			return info
		}
	}

	data := getModels()
	if data == nil {
		data = &staticModelsJSON{}
	}
	for _, models := range [][]*ModelInfo{
		data.Claude,
		data.Gemini,
		data.Vertex,
		data.GeminiCLI,
		data.AIStudio,
		data.CodexPro,
		data.Kimi,
		data.Antigravity,
		data.XAI,
		data.Meta,
		data.Copilot,
		data.Qoder,
		data.GoogleUltra,
		// Keep the existing lookup order for bare IDs shared with independent catalogs.
		additionalCatalog,
		GetGitHubCopilotModels(),
		GetKiroModels(),
		GetKiloModels(),
		GetAmazonQModels(),
		GetCommandCodeModels(),
	} {
		if model := findStaticModel(models, modelID); model != nil {
			return cloneModelInfo(model)
		}
	}
	if strings.HasPrefix(modelID, "claude-") {
		return LookupStaticModelInfoByChannel(modelID, "claude")
	}
	return nil
}

func findStaticModel(models []*ModelInfo, modelID string) *ModelInfo {
	for _, model := range models {
		if model != nil && model.ID == modelID {
			return model
		}
	}
	return nil
}

// defaultCopilotClaudeContextLength is the conservative prompt token limit for
// Claude models accessed via the GitHub Copilot API. Individual accounts are
// capped at 128K; business accounts at 168K. When the dynamic /models API fetch
// succeeds, the real per-account limit overrides this value. This constant is
// only used as a safe fallback.
const defaultCopilotClaudeContextLength = 128000

// GetGitHubCopilotModels returns the available models for GitHub Copilot.
// These models are available through the GitHub Copilot API at api.githubcopilot.com.
func GetGitHubCopilotModels() []*ModelInfo {
	now := int64(1732752000) // 2024-11-27
	copilotClaudeEndpoints := []string{"/chat/completions", "/messages"}
	gpt4oEntries := []struct {
		ID          string
		DisplayName string
		Description string
	}{
		{ID: "gpt-4o-2024-11-20", DisplayName: "GPT-4o (2024-11-20)", Description: "OpenAI GPT-4o 2024-11-20 via GitHub Copilot"},
		{ID: "gpt-4o-2024-08-06", DisplayName: "GPT-4o (2024-08-06)", Description: "OpenAI GPT-4o 2024-08-06 via GitHub Copilot"},
		{ID: "gpt-4o-2024-05-13", DisplayName: "GPT-4o (2024-05-13)", Description: "OpenAI GPT-4o 2024-05-13 via GitHub Copilot"},
		{ID: "gpt-4o", DisplayName: "GPT-4o", Description: "OpenAI GPT-4o via GitHub Copilot"},
		{ID: "gpt-4-o-preview", DisplayName: "GPT-4-o Preview", Description: "OpenAI GPT-4-o Preview via GitHub Copilot"},
	}

	models := []*ModelInfo{
		{
			ID:                  "gpt-4.1",
			Object:              "model",
			Created:             now,
			OwnedBy:             "github-copilot",
			Type:                "github-copilot",
			DisplayName:         "GPT-4.1",
			Description:         "OpenAI GPT-4.1 via GitHub Copilot",
			ContextLength:       128000,
			MaxCompletionTokens: 16384,
			SupportedEndpoints:  []string{"/chat/completions", "/responses"},
		},
	}

	for _, entry := range gpt4oEntries {
		models = append(models, &ModelInfo{
			ID:                  entry.ID,
			Object:              "model",
			Created:             now,
			OwnedBy:             "github-copilot",
			Type:                "github-copilot",
			DisplayName:         entry.DisplayName,
			Description:         entry.Description,
			ContextLength:       128000,
			MaxCompletionTokens: 16384,
			SupportedEndpoints:  []string{"/chat/completions", "/responses"},
		})
	}

	return append(models, []*ModelInfo{
		{
			ID:                  "gpt-5",
			Object:              "model",
			Created:             now,
			OwnedBy:             "github-copilot",
			Type:                "github-copilot",
			DisplayName:         "GPT-5",
			Description:         "OpenAI GPT-5 via GitHub Copilot",
			ContextLength:       200000,
			MaxCompletionTokens: 32768,
			SupportedEndpoints:  []string{"/chat/completions", "/responses"},
			Thinking:            &ThinkingSupport{Levels: []string{"low", "medium", "high"}},
		},
		{
			ID:                  "gpt-5-mini",
			Object:              "model",
			Created:             now,
			OwnedBy:             "github-copilot",
			Type:                "github-copilot",
			DisplayName:         "GPT-5 Mini",
			Description:         "OpenAI GPT-5 Mini via GitHub Copilot",
			ContextLength:       128000,
			MaxCompletionTokens: 16384,
			SupportedEndpoints:  []string{"/chat/completions", "/responses"},
			Thinking:            &ThinkingSupport{Levels: []string{"low", "medium", "high"}},
		},
		{
			ID:                  "gpt-5-codex",
			Object:              "model",
			Created:             now,
			OwnedBy:             "github-copilot",
			Type:                "github-copilot",
			DisplayName:         "GPT-5 Codex",
			Description:         "OpenAI GPT-5 Codex via GitHub Copilot",
			ContextLength:       200000,
			MaxCompletionTokens: 32768,
			SupportedEndpoints:  []string{"/responses"},
			Thinking:            &ThinkingSupport{Levels: []string{"low", "medium", "high"}},
		},
		{
			ID:                  "gpt-5.1",
			Object:              "model",
			Created:             now,
			OwnedBy:             "github-copilot",
			Type:                "github-copilot",
			DisplayName:         "GPT-5.1",
			Description:         "OpenAI GPT-5.1 via GitHub Copilot",
			ContextLength:       200000,
			MaxCompletionTokens: 32768,
			SupportedEndpoints:  []string{"/chat/completions", "/responses"},
			Thinking:            &ThinkingSupport{Levels: []string{"none", "low", "medium", "high"}},
		},
		{
			ID:                  "gpt-5.1-codex",
			Object:              "model",
			Created:             now,
			OwnedBy:             "github-copilot",
			Type:                "github-copilot",
			DisplayName:         "GPT-5.1 Codex",
			Description:         "OpenAI GPT-5.1 Codex via GitHub Copilot",
			ContextLength:       200000,
			MaxCompletionTokens: 32768,
			SupportedEndpoints:  []string{"/responses"},
			Thinking:            &ThinkingSupport{Levels: []string{"none", "low", "medium", "high"}},
		},
		{
			ID:                  "gpt-5.1-codex-mini",
			Object:              "model",
			Created:             now,
			OwnedBy:             "github-copilot",
			Type:                "github-copilot",
			DisplayName:         "GPT-5.1 Codex Mini",
			Description:         "OpenAI GPT-5.1 Codex Mini via GitHub Copilot",
			ContextLength:       128000,
			MaxCompletionTokens: 16384,
			SupportedEndpoints:  []string{"/responses"},
			Thinking:            &ThinkingSupport{Levels: []string{"none", "low", "medium", "high"}},
		},
		{
			ID:                  "gpt-5.1-codex-max",
			Object:              "model",
			Created:             now,
			OwnedBy:             "github-copilot",
			Type:                "github-copilot",
			DisplayName:         "GPT-5.1 Codex Max",
			Description:         "OpenAI GPT-5.1 Codex Max via GitHub Copilot",
			ContextLength:       200000,
			MaxCompletionTokens: 32768,
			SupportedEndpoints:  []string{"/responses"},
			Thinking:            &ThinkingSupport{Levels: []string{"none", "low", "medium", "high", "xhigh"}},
		},
		{
			ID:                  "gpt-5.2",
			Object:              "model",
			Created:             now,
			OwnedBy:             "github-copilot",
			Type:                "github-copilot",
			DisplayName:         "GPT-5.2",
			Description:         "OpenAI GPT-5.2 via GitHub Copilot",
			ContextLength:       200000,
			MaxCompletionTokens: 32768,
			SupportedEndpoints:  []string{"/chat/completions", "/responses"},
			Thinking:            &ThinkingSupport{Levels: []string{"none", "low", "medium", "high", "xhigh"}},
		},
		{
			ID:                  "gpt-5.2-codex",
			Object:              "model",
			Created:             now,
			OwnedBy:             "github-copilot",
			Type:                "github-copilot",
			DisplayName:         "GPT-5.2 Codex",
			Description:         "OpenAI GPT-5.2 Codex via GitHub Copilot",
			ContextLength:       200000,
			MaxCompletionTokens: 32768,
			SupportedEndpoints:  []string{"/responses"},
			Thinking:            &ThinkingSupport{Levels: []string{"none", "low", "medium", "high", "xhigh"}},
		},
		{
			ID:                  "gpt-5.3-codex",
			Object:              "model",
			Created:             now,
			OwnedBy:             "github-copilot",
			Type:                "github-copilot",
			DisplayName:         "GPT-5.3 Codex",
			Description:         "OpenAI GPT-5.3 Codex via GitHub Copilot",
			ContextLength:       200000,
			MaxCompletionTokens: 32768,
			SupportedEndpoints:  []string{"/responses"},
			Thinking:            &ThinkingSupport{Levels: []string{"none", "low", "medium", "high", "xhigh"}},
		},
		{
			ID:                  "gpt-5.4",
			Object:              "model",
			Created:             now,
			OwnedBy:             "github-copilot",
			Type:                "github-copilot",
			DisplayName:         "GPT-5.4",
			Description:         "OpenAI GPT-5.4 via GitHub Copilot",
			ContextLength:       200000,
			MaxCompletionTokens: 32768,
			SupportedEndpoints:  []string{"/responses"},
			Thinking:            &ThinkingSupport{Levels: []string{"none", "low", "medium", "high", "xhigh"}},
		},
		{
			ID:                  "gpt-5.4-mini",
			Object:              "model",
			Created:             now,
			OwnedBy:             "github-copilot",
			Type:                "github-copilot",
			DisplayName:         "GPT-5.4 mini",
			Description:         "OpenAI GPT-5.4 mini via GitHub Copilot",
			ContextLength:       200000,
			MaxCompletionTokens: 32768,
			SupportedEndpoints:  []string{"/responses"},
			Thinking:            &ThinkingSupport{Levels: []string{"none", "low", "medium", "high", "xhigh"}},
		},
		{
			ID:                  "claude-haiku-4.5",
			Object:              "model",
			Created:             now,
			OwnedBy:             "github-copilot",
			Type:                "github-copilot",
			DisplayName:         "Claude Haiku 4.5",
			Description:         "Anthropic Claude Haiku 4.5 via GitHub Copilot",
			ContextLength:       defaultCopilotClaudeContextLength,
			MaxCompletionTokens: 64000,
			SupportedEndpoints:  copilotClaudeEndpoints,
		},
		{
			ID:                  "claude-opus-4.1",
			Object:              "model",
			Created:             now,
			OwnedBy:             "github-copilot",
			Type:                "github-copilot",
			DisplayName:         "Claude Opus 4.1",
			Description:         "Anthropic Claude Opus 4.1 via GitHub Copilot",
			ContextLength:       defaultCopilotClaudeContextLength,
			MaxCompletionTokens: 32000,
			SupportedEndpoints:  copilotClaudeEndpoints,
		},
		{
			ID:                  "claude-opus-4.5",
			Object:              "model",
			Created:             now,
			OwnedBy:             "github-copilot",
			Type:                "github-copilot",
			DisplayName:         "Claude Opus 4.5",
			Description:         "Anthropic Claude Opus 4.5 via GitHub Copilot",
			ContextLength:       defaultCopilotClaudeContextLength,
			MaxCompletionTokens: 64000,
			SupportedEndpoints:  copilotClaudeEndpoints,
			Thinking:            &ThinkingSupport{Levels: []string{"low", "medium", "high"}},
		},
		{
			ID:                  "claude-opus-4.6",
			Object:              "model",
			Created:             now,
			OwnedBy:             "github-copilot",
			Type:                "github-copilot",
			DisplayName:         "Claude Opus 4.6",
			Description:         "Anthropic Claude Opus 4.6 via GitHub Copilot",
			ContextLength:       defaultCopilotClaudeContextLength,
			MaxCompletionTokens: 64000,
			SupportedEndpoints:  copilotClaudeEndpoints,
			Thinking:            &ThinkingSupport{Levels: []string{"low", "medium", "high"}},
		},
		{
			ID:                  "claude-sonnet-4",
			Object:              "model",
			Created:             now,
			OwnedBy:             "github-copilot",
			Type:                "github-copilot",
			DisplayName:         "Claude Sonnet 4",
			Description:         "Anthropic Claude Sonnet 4 via GitHub Copilot",
			ContextLength:       defaultCopilotClaudeContextLength,
			MaxCompletionTokens: 64000,
			SupportedEndpoints:  copilotClaudeEndpoints,
			Thinking:            &ThinkingSupport{Levels: []string{"low", "medium", "high"}},
		},
		{
			ID:                  "claude-sonnet-4.5",
			Object:              "model",
			Created:             now,
			OwnedBy:             "github-copilot",
			Type:                "github-copilot",
			DisplayName:         "Claude Sonnet 4.5",
			Description:         "Anthropic Claude Sonnet 4.5 via GitHub Copilot",
			ContextLength:       defaultCopilotClaudeContextLength,
			MaxCompletionTokens: 64000,
			SupportedEndpoints:  copilotClaudeEndpoints,
			Thinking:            &ThinkingSupport{Levels: []string{"low", "medium", "high"}},
		},
		{
			ID:                  "claude-sonnet-4.6",
			Object:              "model",
			Created:             now,
			OwnedBy:             "github-copilot",
			Type:                "github-copilot",
			DisplayName:         "Claude Sonnet 4.6",
			Description:         "Anthropic Claude Sonnet 4.6 via GitHub Copilot",
			ContextLength:       defaultCopilotClaudeContextLength,
			MaxCompletionTokens: 64000,
			SupportedEndpoints:  copilotClaudeEndpoints,
			Thinking:            &ThinkingSupport{Levels: []string{"low", "medium", "high"}},
		},
		{
			ID:                  "gemini-2.5-pro",
			Object:              "model",
			Created:             now,
			OwnedBy:             "github-copilot",
			Type:                "github-copilot",
			DisplayName:         "Gemini 2.5 Pro",
			Description:         "Google Gemini 2.5 Pro via GitHub Copilot",
			ContextLength:       1048576,
			MaxCompletionTokens: 65536,
			SupportedEndpoints:  []string{"/chat/completions"},
		},
		{
			ID:                  "gemini-3-pro-preview",
			Object:              "model",
			Created:             now,
			OwnedBy:             "github-copilot",
			Type:                "github-copilot",
			DisplayName:         "Gemini 3 Pro (Preview)",
			Description:         "Google Gemini 3 Pro Preview via GitHub Copilot",
			ContextLength:       1048576,
			MaxCompletionTokens: 65536,
			SupportedEndpoints:  []string{"/chat/completions"},
		},
		{
			ID:                  "gemini-3.1-pro-preview",
			Object:              "model",
			Created:             now,
			OwnedBy:             "github-copilot",
			Type:                "github-copilot",
			DisplayName:         "Gemini 3.1 Pro (Preview)",
			Description:         "Google Gemini 3.1 Pro Preview via GitHub Copilot",
			ContextLength:       173000,
			MaxCompletionTokens: 65536,
			SupportedEndpoints:  []string{"/chat/completions"},
		},
		{
			ID:                  "gemini-3-flash-preview",
			Object:              "model",
			Created:             now,
			OwnedBy:             "github-copilot",
			Type:                "github-copilot",
			DisplayName:         "Gemini 3 Flash (Preview)",
			Description:         "Google Gemini 3 Flash Preview via GitHub Copilot",
			ContextLength:       173000,
			MaxCompletionTokens: 65536,
			SupportedEndpoints:  []string{"/chat/completions"},
		},
		{
			ID:                  "grok-code-fast-1",
			Object:              "model",
			Created:             now,
			OwnedBy:             "github-copilot",
			Type:                "github-copilot",
			DisplayName:         "Grok Code Fast 1",
			Description:         "xAI Grok Code Fast 1 via GitHub Copilot",
			ContextLength:       128000,
			MaxCompletionTokens: 16384,
		},
		{
			ID:                  "oswe-vscode-prime",
			Object:              "model",
			Created:             now,
			OwnedBy:             "github-copilot",
			Type:                "github-copilot",
			DisplayName:         "Raptor mini (Preview)",
			Description:         "Raptor mini via GitHub Copilot",
			ContextLength:       128000,
			MaxCompletionTokens: 16384,
			SupportedEndpoints:  []string{"/chat/completions", "/responses"},
		},
	}...)
}

// GetKiroModels returns Kiro-hosted fallback model definitions.
//
// Dynamic Kiro discovery remains the primary source of truth. This small
// fallback set mirrors the built-in Kiro OAuth aliases and prevents a valid
// Kiro auth from registering zero models when model discovery is temporarily
// unavailable.
func GetKiroModels() []*ModelInfo {
	now := int64(1732752000) // 2024-11-27
	endpoints := []string{"/chat/completions", "/messages"}
	entries := []struct {
		id          string
		displayName string
		description string
	}{
		{
			id:          "kiro-claude-sonnet-4-6",
			displayName: "Claude Sonnet 4.6",
			description: "Claude Sonnet 4.6 via Kiro",
		},
		{
			id:          "kiro-claude-sonnet-4-5",
			displayName: "Claude Sonnet 4.5",
			description: "Claude Sonnet 4.5 via Kiro",
		},
		{
			id:          "kiro-claude-sonnet-4",
			displayName: "Claude Sonnet 4",
			description: "Claude Sonnet 4 via Kiro",
		},
		{
			id:          "kiro-claude-opus-4-7",
			displayName: "Claude Opus 4.7",
			description: "Claude Opus 4.7 via Kiro",
		},
		{
			id:          "kiro-claude-opus-4-6",
			displayName: "Claude Opus 4.6",
			description: "Claude Opus 4.6 via Kiro",
		},
		{
			id:          "kiro-claude-opus-4-5",
			displayName: "Claude Opus 4.5",
			description: "Claude Opus 4.5 via Kiro",
		},
		{
			id:          "kiro-claude-haiku-4-5",
			displayName: "Claude Haiku 4.5",
			description: "Claude Haiku 4.5 via Kiro",
		},
	}

	models := make([]*ModelInfo, 0, len(entries))
	for _, entry := range entries {
		models = append(models, &ModelInfo{
			ID:                  entry.id,
			Object:              "model",
			Created:             now,
			OwnedBy:             "kiro",
			Type:                "kiro",
			DisplayName:         entry.displayName,
			Description:         entry.description,
			ContextLength:       200000,
			MaxCompletionTokens: 64000,
			SupportedEndpoints:  endpoints,
			Thinking:            cloneThinkingSupport(DefaultKiroThinkingSupport),
		})
	}
	return models
}

// GetAmazonQModels returns the Amazon Q (AWS CodeWhisperer) model definitions.
// These models use the same API as Kiro and share the same executor.
func GetAmazonQModels() []*ModelInfo {
	return []*ModelInfo{
		{
			ID:                  "amazonq-auto",
			Object:              "model",
			Created:             1732752000,
			OwnedBy:             "aws",
			Type:                "kiro", // Uses Kiro executor - same API
			DisplayName:         "Amazon Q Auto",
			Description:         "Automatic model selection by Amazon Q",
			ContextLength:       200000,
			MaxCompletionTokens: 64000,
		},
		{
			ID:                  "amazonq-claude-opus-4.5",
			Object:              "model",
			Created:             1732752000,
			OwnedBy:             "aws",
			Type:                "kiro",
			DisplayName:         "Amazon Q Claude Opus 4.5",
			Description:         "Claude Opus 4.5 via Amazon Q (2.2x credit)",
			ContextLength:       200000,
			MaxCompletionTokens: 64000,
		},
		{
			ID:                  "amazonq-claude-sonnet-4.5",
			Object:              "model",
			Created:             1732752000,
			OwnedBy:             "aws",
			Type:                "kiro",
			DisplayName:         "Amazon Q Claude Sonnet 4.5",
			Description:         "Claude Sonnet 4.5 via Amazon Q (1.3x credit)",
			ContextLength:       200000,
			MaxCompletionTokens: 64000,
		},
		{
			ID:                  "amazonq-claude-sonnet-4",
			Object:              "model",
			Created:             1732752000,
			OwnedBy:             "aws",
			Type:                "kiro",
			DisplayName:         "Amazon Q Claude Sonnet 4",
			Description:         "Claude Sonnet 4 via Amazon Q (1.3x credit)",
			ContextLength:       200000,
			MaxCompletionTokens: 64000,
		},
		{
			ID:                  "amazonq-claude-haiku-4.5",
			Object:              "model",
			Created:             1732752000,
			OwnedBy:             "aws",
			Type:                "kiro",
			DisplayName:         "Amazon Q Claude Haiku 4.5",
			Description:         "Claude Haiku 4.5 via Amazon Q (0.4x credit)",
			ContextLength:       200000,
			MaxCompletionTokens: 64000,
		},
	}
}

// GetQoderModels returns the Qoder model definitions.
func GetQoderModels() []*ModelInfo {
	return cloneModelInfos(getModels().Qoder)
}

// claudeFamilyModelIDs returns the catalog IDs a Claude model variant may belong
// to: without a "[...]" context suffix, then also without a "-YYYYMMDD" date.
func claudeFamilyModelIDs(modelID string) []string {
	if !strings.HasPrefix(modelID, "claude-") {
		return nil
	}
	var ids []string
	base := modelID
	if i := strings.IndexByte(base, '['); i > 0 && strings.HasSuffix(base, "]") {
		base = base[:i]
		ids = append(ids, base)
	}
	if n := len(base); n > 9 && base[n-9] == '-' && isEightDigits(base[n-8:]) {
		ids = append(ids, base[:n-9])
	}
	return ids
}

func isEightDigits(s string) bool {
	if len(s) != 8 {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}
