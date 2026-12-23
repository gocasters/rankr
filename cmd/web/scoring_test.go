package main

import (
	"context"
	"encoding/base64"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/gocasters/rankr/pkg/httpserver"
	"github.com/stretchr/testify/require"
)

func TestScoringPage(t *testing.T) {
	for _, tt := range []struct {
		name, flag, body string
		status           int
		want             string
	}{
		{"default", "", "", 404, ""},
		{"off", "false", "", 404, ""},
		{"live", "true", `{"version":"legacy","rules":[{"event":"issue_opened","points":43}]}`, 200, "۴۳"},
		{"v1", "true", `{"version":"v1","daily_review_cap":12,"rules":[{"event":"merged_pull_request","points":27},{"event":"merged_review","points":9}]}`, 200, "۱۲"},
		{"outage", "true", "", 502, "دریافت قوانین"},
		{"missing version", "true", `{"rules":[{"event":"issue_opened","points":1}]}`, 502, "دریافت قوانین"},
		{"missing points", "true", `{"version":"legacy","rules":[{"event":"issue_opened"}]}`, 502, "دریافت قوانین"},
		{"empty", "true", `{"version":"legacy","rules":[]}`, 502, "دریافت قوانین"},
		{"missing cap", "true", `{"version":"v1","rules":[{"event":"merged_review","points":9}]}`, 502, "دریافت قوانین"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			clearWebTestEnvironment(t)
			api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if tt.status == 404 || r.URL.Path != "/v1/scoring/rules" || r.Method != "GET" {
					t.Errorf("unexpected request %s", r.URL)
				}
				if tt.body == "" {
					http.Error(w, "internal details", http.StatusServiceUnavailable)
					return
				}
				_, _ = w.Write([]byte(tt.body))
			}))
			defer api.Close()
			cfg := fmt.Sprintf("http_server: {port: 8085}\nweb: {enabled: true}\nscoring_api: {base_url: %q, timeout: 2s}\n", api.URL)
			file := filepath.Join(t.TempDir(), "config.yml")
			require.NoError(t, os.WriteFile(file, []byte(cfg), 0600))
			t.Setenv("CONFIG_PATH", file)
			if tt.flag != "" {
				t.Setenv("WEB__WEB__SCORING_PAGE", tt.flag)
			}
			root := newRootCommand(func(_ context.Context, s *httpserver.Server) error {
				rec := httptest.NewRecorder()
				req := httptest.NewRequest("GET", "/scoring", nil)
				if tt.status == 404 {
					// Observe the missing route past auth, as in TestServeLeaderboardRoute.
					req.Header.Set("X-User-Info", base64.StdEncoding.EncodeToString([]byte(`{"id":42}`)))
				}
				s.GetRouter().ServeHTTP(rec, req)
				require.Equal(t, tt.status, rec.Code)
				html := rec.Body.String()
				require.Contains(t, html, tt.want)
				require.NotContains(t, html, "internal details")
				if tt.status == 200 {
					require.Contains(t, html, `dir="rtl"`)
					if tt.name == "v1" {
						require.Contains(t, html, ">v1<")
						require.Contains(t, html, "۲۷")
						require.Contains(t, html, "پول\u200cریکوئست ادغام\u200cشده")
					} else {
						require.Contains(t, html, ">legacy<")
						require.Contains(t, html, "ثبت ایشو")
					}
				}
				return nil
			})
			root.SetArgs([]string{"serve"})
			require.NoError(t, root.ExecuteContext(t.Context()))
		})
	}
}
