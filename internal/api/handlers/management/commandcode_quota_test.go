package management

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/pluginhost"
	coreauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
)

func newCommandCodeQuotaTestHandler(t *testing.T) (*Handler, *coreauth.Manager, string) {
	t.Helper()
	manager := coreauth.NewManager(nil, nil, nil)
	auth := &coreauth.Auth{
		ID:       "commandcode-quota-auth",
		Provider: "commandcode",
		Attributes: map[string]string{
			"api_key":  "test-key",
			"base_url": "http://127.0.0.1:1",
		},
	}
	authIndex := auth.EnsureIndex()
	if _, errRegister := manager.Register(context.Background(), auth); errRegister != nil {
		t.Fatalf("failed to register auth record: %v", errRegister)
	}
	return NewHandlerWithoutConfigFilePath(&config.Config{AuthDir: t.TempDir()}, manager), manager, authIndex
}

func TestCommandCodePanelQuotaByCredential(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.Header.Get("Authorization") {
		case "Bearer first":
			switch r.URL.Path {
			case "/v1/billing/credits":
				_, _ = w.Write([]byte(`{"credits":{"monthlyCredits":6,"purchasedCredits":2},"windowLimits":{"fiveHour":{"used":1,"cap":4,"resetAt":1800000000},"weekly":{"used":12,"cap":10,"resetAt":1800000000000}}}`))
			case "/v1/usage/summary":
				_, _ = w.Write([]byte(`{"totalCost":1.5}`))
			default:
				_, _ = w.Write([]byte(`{}`))
			}
		case "Bearer second":
			if r.URL.Path == "/v1/billing/subscriptions" {
				_, _ = w.Write([]byte(`{"success":true,"data":{"planId":"individual-go"}}`))
			} else {
				w.WriteHeader(http.StatusServiceUnavailable)
			}
		default:
			w.WriteHeader(http.StatusUnauthorized)
		}
	}))
	defer upstream.Close()

	manager := coreauth.NewManager(nil, nil, nil)
	for _, key := range []string{"first", "second", "expired"} {
		auth := &coreauth.Auth{
			ID: key, Provider: "commandcode",
			Attributes: map[string]string{"runtime_only": "true", "api_key": key, "base_url": upstream.URL},
		}
		if _, err := manager.Register(context.Background(), auth); err != nil {
			t.Fatal(err)
		}
	}
	h := NewHandlerWithoutConfigFilePath(&config.Config{AuthDir: t.TempDir()}, manager)
	router := gin.New()
	v8 := router.Group("/v8/management", func(c *gin.Context) { c.Set(ConfigV8ContextKey, true) })
	v8.GET("/credentials", h.ListAuthFiles)
	v8.POST("/plugins/:id/quota", h.FetchPluginQuota)
	type credential struct {
		ID       string `json:"id"`
		Index    string `json:"auth_index"`
		Route    string `json:"quota_plugin_id"`
		Provider string `json:"quota_provider"`
		Supports bool   `json:"supports_quota"`
	}
	list := func() []credential {
		t.Helper()
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v8/management/credentials", nil))
		var data struct {
			Files []credential `json:"files"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &data); err != nil || len(data.Files) != 3 {
			t.Fatalf("credential discovery: %v, response %s", err, rec.Body.String())
		}
		return data.Files
	}
	for _, file := range list() {
		if !file.Supports || file.Provider != "commandcode" || file.Route != commandCodeQuotaRouteID || file.Index == "" {
			t.Fatalf("missing Command Code quota route: %+v", file)
		}
		path := "/v8/management/plugins/" + url.QueryEscape(file.Route) + "/quota"
		body := strings.NewReader(`{"auth_index":"` + file.Index + `"}`)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, path, body))
		if file.ID == "expired" {
			if rec.Code != http.StatusBadGateway {
				t.Fatalf("unavailable quota: got %d, want 502", rec.Code)
			}
			continue
		}
		var panel pluginapi.QuotaFetchResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &panel); err != nil || rec.Code != http.StatusOK {
			t.Fatalf("quota for %s: status %d, body %s", file.ID, rec.Code, rec.Body.String())
		}
		switch file.ID {
		case "first":
			if len(panel.Summary) != 2 || panel.Summary[0].Value != 8 || panel.Summary[1].Value != 1.5 ||
				len(panel.Groups) != 1 || len(panel.Groups[0].Buckets) != 2 {
				t.Fatalf("balance, spend or windows missing: %+v", panel)
			}
			buckets := panel.Groups[0].Buckets
			if buckets[0].RemainingFraction != 0.75 || buckets[1].RemainingFraction != 0 ||
				buckets[0].ResetTime != "2027-01-15T08:00:00Z" || buckets[1].ResetTime != buckets[0].ResetTime {
				t.Errorf("unexpected windows: %+v", buckets)
			}
		case "second":
			if panel.Subscription == nil || panel.Subscription.TierName != "Go" || len(panel.Summary) != 0 || len(panel.Groups) != 0 {
				t.Errorf("unexpected partial quota: %+v", panel)
			}
		}
	}

	host := pluginhost.New()
	host.RegisterPluginForTest("custom-quota", pluginapi.Plugin{
		Capabilities: pluginapi.Capabilities{QuotaProvider: &mockQuotaProvider{identifier: "commandcode"}},
	})
	h.SetPluginHost(host)
	for _, file := range list() {
		if file.Route != "custom-quota" {
			t.Errorf("selected route = %q, want custom-quota", file.Route)
		}
	}
}

func TestCommandCodeQuotaRejectsUnknownIndex(t *testing.T) {
	h, _, _ := newCommandCodeQuotaTestHandler(t)
	if h.findCommandCodeAuth("unknown-index") != nil || h.findCommandCodeAuth("") == nil {
		t.Fatal("only an omitted index may select the default credential")
	}
}

func TestGetCommandCodeQuota_RequiresCredential(t *testing.T) {
	manager := coreauth.NewManager(nil, nil, nil)
	h := NewHandlerWithoutConfigFilePath(&config.Config{AuthDir: t.TempDir()}, manager)

	rec := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(rec)
	ctx.Request = httptest.NewRequest(http.MethodGet, "/v0/management/commandcode-quota", nil)
	h.GetCommandCodeQuota(ctx)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want %d body=%s", rec.Code, http.StatusBadRequest, rec.Body.String())
	}
}

func TestGetCommandCodeQuota_ReportsUpstreamFailures(t *testing.T) {
	// The credential points at an unroutable base_url: every endpoint fails, so
	// the handler must surface the aggregated errors rather than a 500.
	h, _, authIndex := newCommandCodeQuotaTestHandler(t)

	rec := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(rec)
	ctx.Request = httptest.NewRequest(http.MethodGet, "/v0/management/commandcode-quota?auth_index="+authIndex, nil)
	h.GetCommandCodeQuota(ctx)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d body=%s", rec.Code, http.StatusOK, rec.Body.String())
	}

	var payload struct {
		Usage struct {
			TotalRemaining float64 `json:"totalRemaining"`
		} `json:"usage"`
		Errors []string `json:"errors"`
	}
	if errUnmarshal := json.Unmarshal(rec.Body.Bytes(), &payload); errUnmarshal != nil {
		t.Fatalf("failed to decode response: %v body=%s", errUnmarshal, rec.Body.String())
	}
	if len(payload.Errors) == 0 {
		t.Errorf("errors empty, want per-endpoint failures reported")
	}
	if payload.Usage.TotalRemaining != 0 {
		t.Errorf("totalRemaining = %v, want 0", payload.Usage.TotalRemaining)
	}
}

func TestGetCommandCodeQuota_UsesPerCredentialBaseURL(t *testing.T) {
	var hits int
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/whoami":
			_, _ = w.Write([]byte(`{"success":true,"user":{"userName":"tester"}}`))
		case "/v1/billing/credits":
			_, _ = w.Write([]byte(`{"credits":{"monthlyCredits":4}}`))
		case "/v1/billing/subscriptions":
			_, _ = w.Write([]byte(`{"success":true,"data":{"planId":"individual-go","status":"active"}}`))
		case "/v1/usage/summary":
			_, _ = w.Write([]byte(`{"totalCost":1}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer upstream.Close()

	manager := coreauth.NewManager(nil, nil, nil)
	auth := &coreauth.Auth{
		ID:         "commandcode-quota-base-url",
		Provider:   "commandcode",
		Attributes: map[string]string{"api_key": "test-key", "base_url": upstream.URL},
	}
	authIndex := auth.EnsureIndex()
	if _, errRegister := manager.Register(context.Background(), auth); errRegister != nil {
		t.Fatalf("failed to register auth record: %v", errRegister)
	}
	h := NewHandlerWithoutConfigFilePath(&config.Config{AuthDir: t.TempDir()}, manager)

	rec := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(rec)
	ctx.Request = httptest.NewRequest(http.MethodGet, "/v0/management/commandcode-quota?auth_index="+authIndex, nil)
	h.GetCommandCodeQuota(ctx)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d body=%s", rec.Code, http.StatusOK, rec.Body.String())
	}
	if hits != 4 {
		t.Errorf("upstream hits = %d, want 4", hits)
	}

	var payload struct {
		Plan struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"plan"`
		Usage struct {
			TotalRemaining float64 `json:"totalRemaining"`
			TotalSpent     float64 `json:"totalSpent"`
		} `json:"usage"`
	}
	if errUnmarshal := json.Unmarshal(rec.Body.Bytes(), &payload); errUnmarshal != nil {
		t.Fatalf("failed to decode response: %v body=%s", errUnmarshal, rec.Body.String())
	}
	if payload.Plan.ID != "individual-go" || payload.Plan.Name != "Go" {
		t.Errorf("plan = %+v", payload.Plan)
	}
	if payload.Usage.TotalRemaining != 4 || payload.Usage.TotalSpent != 1 {
		t.Errorf("usage = %+v", payload.Usage)
	}
}
