package web

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Arecardo/xr_crypto/internal/advisor"
	"github.com/Arecardo/xr_crypto/internal/bybit"
	"github.com/Arecardo/xr_crypto/internal/rules"
)

func TestGenerateEndpoint(t *testing.T) {
	calls, refuse := 0, error(nil)
	srv := httptest.NewServer(Handler(func() map[string]bybit.Quote { return nil }, NewAccount(nil).View,
		func() advisor.View { return advisor.View{} }, func() error { calls++; return refuse }, noReview,
		&rules.Store{Path: filepath.Join(t.TempDir(), "r.json")}, Watchlist{}))
	t.Cleanup(srv.Close)
	post := func(origin, kind string) int {
		req, _ := http.NewRequest(http.MethodPost, srv.URL+"/advice", strings.NewReader("{}"))
		req.Host = "127.0.0.1:8080"
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		req.Header.Set("Content-Type", kind)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	// Each call costs money, so another site must not be able to make one.
	for _, c := range []struct{ origin, kind string }{{"", "application/json"}, {"http://evil.example", "application/json"}, {"http://127.0.0.1:8080", "text/plain"}} {
		if code := post(c.origin, c.kind); code != 403 {
			t.Errorf("%+v: %d", c, code)
		}
	}
	if calls != 0 {
		t.Fatalf("calls = %d", calls)
	}
	if code := post("http://127.0.0.1:8080", "application/json"); code != 202 || calls != 1 {
		t.Errorf("accepted: %d, calls %d", code, calls)
	}
	refuse = errors.New("正在生成中")
	if code := post("http://127.0.0.1:8080", "application/json"); code != 429 {
		t.Errorf("refused: %d", code)
	}
}
