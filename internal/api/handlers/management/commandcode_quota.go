package management

import (
	"math"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/runtime/executor/helps"
	coreauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
	log "github.com/sirupsen/logrus"
)

// The colon reserves this quota route outside the installable plugin ID namespace.
const commandCodeQuotaRouteID = "builtin:commandcode"

// GetCommandCodeQuota returns the credit, plan and rate-limit snapshot for a
// Command Code credential.
//
// Endpoint:
//
//	GET /v0/management/commandcode-quota
//
// Query Parameters (optional):
//   - auth_index: The credential "auth_index" from GET /v0/management/auth-files.
//     If omitted, the first available Command Code credential is used.
//
// The snapshot combines /v1/whoami?limits=1, /v1/billing/credits,
// /v1/billing/subscriptions and /v1/usage/summary — the same endpoints
// the official CLI reads for its /usage view — plus derived credit totals and
// the consumption percentage. Per-endpoint failures are reported in "errors"
// while the remaining sections are still returned.
//
// Example:
//
//	curl -sS -X GET "http://127.0.0.1:8317/v0/management/commandcode-quota?auth_index=<AUTH_INDEX>" \
//	  -H "Authorization: Bearer <MANAGEMENT_KEY>"
func (h *Handler) GetCommandCodeQuota(c *gin.Context) {
	authIndex := strings.TrimSpace(c.Query("auth_index"))
	if authIndex == "" {
		authIndex = strings.TrimSpace(c.Query("authIndex"))
	}
	if authIndex == "" {
		authIndex = strings.TrimSpace(c.Query("AuthIndex"))
	}

	if h == nil || h.authManager == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "core auth manager unavailable"})
		return
	}

	auth := h.findCommandCodeAuth(authIndex)
	if auth == nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "no command code credential found"})
		return
	}
	h.serveCommandCodeQuota(c, auth, false)
}

func (h *Handler) serveCommandCodeQuota(c *gin.Context, auth *coreauth.Auth, normalized bool) {
	apiKey := commandCodeQuotaAPIKey(auth)
	if apiKey == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "command code api key not found"})
		return
	}

	client := &http.Client{Transport: h.apiCallTransport(auth, "")}

	quota, err := helps.FetchCommandCodeQuota(c.Request.Context(), client, commandCodeQuotaBaseURL(auth), apiKey)
	if err != nil {
		log.WithError(err).Debug("command code quota request failed")
		c.JSON(http.StatusBadGateway, gin.H{"error": err.Error()})
		return
	}

	if !normalized {
		c.JSON(http.StatusOK, quota)
		return
	}
	panel := commandCodePanelQuota(quota)
	if panel.Subscription == nil && len(panel.Summary) == 0 && len(panel.Groups) == 0 && len(quota.Errors) > 0 {
		c.JSON(http.StatusBadGateway, gin.H{"error": "could not retrieve Command Code quota"})
		return
	}
	c.JSON(http.StatusOK, panel)
}

func commandCodePanelQuota(quota *helps.CommandCodeQuota) pluginapi.QuotaFetchResponse {
	var panel pluginapi.QuotaFetchResponse
	if plan := quota.Plan; plan != nil {
		panel.Subscription = &pluginapi.QuotaSubscription{TierID: plan.ID, TierName: plan.Name}
	}
	if quota.Credits != nil && quota.Usage != nil {
		panel.Summary = append(panel.Summary, pluginapi.QuotaMetric{
			Key: "remaining", Label: "Remaining credits", Value: quota.Usage.TotalRemaining, Unit: "credits",
		})
	}
	if quota.Summary != nil {
		panel.Summary = append(panel.Summary, pluginapi.QuotaMetric{
			Key: "spent", Label: "Period spend", Value: quota.Summary.TotalCost, Format: "currency", Currency: "USD",
		})
	}
	if quota.Credits == nil || quota.Credits.WindowLimits == nil {
		return panel
	}
	limits := quota.Credits.WindowLimits
	group := pluginapi.QuotaGroup{DisplayName: "Usage limits"}
	for _, item := range []struct {
		name   string
		window *helps.CommandCodeQuotaWindow
	}{{"5 hours", limits.FiveHour}, {"Weekly", limits.Weekly}} {
		w := item.window
		if w == nil || w.Cap <= 0 {
			continue
		}
		bucket := pluginapi.QuotaBucket{Window: item.name, RemainingFraction: math.Max(0, math.Min(1, 1-w.Used/w.Cap))}
		if w.ResetAt > 0 {
			reset := time.Unix(w.ResetAt, 0)
			if w.ResetAt >= 1_000_000_000_000 {
				reset = time.UnixMilli(w.ResetAt)
			}
			bucket.ResetTime = reset.UTC().Format(time.RFC3339)
		}
		group.Buckets = append(group.Buckets, bucket)
	}
	if len(group.Buckets) > 0 {
		panel.Groups = []pluginapi.QuotaGroup{group}
	}
	return panel
}

// findCommandCodeAuth uses the first Command Code credential only when the index is omitted.
func (h *Handler) findCommandCodeAuth(authIndex string) *coreauth.Auth {
	if h == nil || h.authManager == nil {
		return nil
	}
	if authIndex = strings.TrimSpace(authIndex); authIndex != "" {
		auth := h.authByIndex(authIndex)
		if auth != nil && strings.EqualFold(strings.TrimSpace(auth.Provider), "commandcode") {
			return auth
		}
		return nil
	}
	for _, auth := range h.authManager.List() {
		if auth != nil && strings.EqualFold(strings.TrimSpace(auth.Provider), "commandcode") {
			return auth
		}
	}
	return nil
}

// commandCodeQuotaAPIKey resolves the API key for a Command Code credential.
func commandCodeQuotaAPIKey(auth *coreauth.Auth) string {
	if auth == nil {
		return ""
	}
	if auth.Attributes != nil {
		if key := strings.TrimSpace(auth.Attributes["api_key"]); key != "" {
			return key
		}
	}
	if auth.Metadata != nil {
		if key, ok := auth.Metadata["api_key"].(string); ok {
			return strings.TrimSpace(key)
		}
	}
	return ""
}

// commandCodeQuotaBaseURL resolves the API origin for a Command Code credential,
// preferring the per-credential override over the production default.
func commandCodeQuotaBaseURL(auth *coreauth.Auth) string {
	if auth != nil {
		if auth.Attributes != nil {
			if base := strings.TrimSpace(auth.Attributes["base_url"]); base != "" {
				return base
			}
		}
		if auth.Metadata != nil {
			if base, ok := auth.Metadata["base_url"].(string); ok {
				if trimmed := strings.TrimSpace(base); trimmed != "" {
					return trimmed
				}
			}
		}
	}
	return helps.DefaultCommandCodeBaseURL
}
