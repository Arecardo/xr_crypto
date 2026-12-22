package web

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Arecardo/xr_crypto/internal/advisor"
	"github.com/Arecardo/xr_crypto/internal/bybit"
	"github.com/Arecardo/xr_crypto/internal/rules"
	"github.com/Arecardo/xr_crypto/internal/watchlist"
)

type watchEnv struct {
	srv      *httptest.Server
	verified []string
	applied  []string
}

func newWatchEnv(t *testing.T) *watchEnv {
	t.Helper()
	e := &watchEnv{}
	w := Watchlist{
		Store: &watchlist.Store{Path: filepath.Join(t.TempDir(), "w.json"), Default: "ANTUSDT"},
		Verify: func(_ context.Context, s string) error {
			e.verified = append(e.verified, s)
			if s == "NOPEUSDT" {
				return errors.New("没有 NOPEUSDT 的行情")
			}
			return nil
		},
		Apply: func(s []string) { e.applied = s },
	}
	e.srv = httptest.NewServer(Handler(func() map[string]bybit.Quote { return nil }, NewAccount(nil).View, func() advisor.View { return advisor.View{} }, noGenerate, noReview,
		&rules.Store{Path: filepath.Join(t.TempDir(), "r.json")}, w))
	t.Cleanup(e.srv.Close)
	return e
}

func (e *watchEnv) post(t *testing.T, body, origin, kind string) (int, string) {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPost, e.srv.URL+"/watchlist", strings.NewReader(body))
	req.Host = "127.0.0.1:8080"
	if origin != "" {
		req.Header.Set("Origin", origin)
	}
	req.Header.Set("Content-Type", kind)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func TestWatchlistGetPost(t *testing.T) {
	e := newWatchEnv(t)
	body, _ := io.ReadAll(get(t, e.srv.URL+"/watchlist", "localhost:8080").Body)
	if !strings.Contains(string(body), `"symbol":"ANTUSDT"`) || !strings.Contains(string(body), `"max":10`) {
		t.Fatalf("default = %s", body)
	}

	code, out := e.post(t, `{"symbols":[{"symbol":"ANTUSDT","ai":false},{"symbol":"BTCUSDT","ai":true}]}`, "http://127.0.0.1:8080", "application/json")
	if code != 200 || !strings.Contains(out, `"symbol":"BTCUSDT","ai":true`) {
		t.Fatalf("post = %d %s", code, out)
	}
	if strings.Join(e.verified, ",") != "ANTUSDT,BTCUSDT" && strings.Join(e.verified, ",") != "BTCUSDT" {
		t.Errorf("verified = %v", e.verified)
	}
	for _, v := range e.verified {
		if v == "ANTUSDT" {
			t.Errorf("a symbol already in the list was verified again: %v", e.verified)
		}
	}
	if strings.Join(e.applied, ",") != "ANTUSDT,BTCUSDT" {
		t.Errorf("applied = %v", e.applied)
	}
}

func TestWatchlistRejects(t *testing.T) {
	e := newWatchEnv(t)
	ok := `{"symbols":[{"symbol":"BTCUSDT","ai":true}]}`
	for name, c := range map[string]struct{ body, origin, kind string }{
		"no origin":     {ok, "", "application/json"},
		"foreign":       {ok, "http://evil.example", "application/json"},
		"form":          {ok, "http://127.0.0.1:8080", "text/plain"},
		"unknown":       {`{"symbols":[{"symbol":"NOPEUSDT","ai":true}]}`, "http://127.0.0.1:8080", "application/json"},
		"malformed":     {`{`, "http://127.0.0.1:8080", "application/json"},
		"invalid entry": {`{"symbols":[]}`, "http://127.0.0.1:8080", "application/json"},
	} {
		if code, _ := e.post(t, c.body, c.origin, c.kind); code < 400 {
			t.Errorf("%s: status %d", name, code)
		}
	}
	if e.applied != nil {
		t.Errorf("applied after only failures: %v", e.applied)
	}
	body, _ := io.ReadAll(get(t, e.srv.URL+"/watchlist", "localhost:8080").Body)
	if !strings.Contains(string(body), "ANTUSDT") || strings.Contains(string(body), "BTCUSDT") {
		t.Errorf("list changed: %s", body)
	}
}

func TestWatchlistKeepsTheOrderItWasGiven(t *testing.T) {
	e := newWatchEnv(t)
	for _, order := range []string{"ETHUSDT,ANTUSDT,BTCUSDT", "BTCUSDT,ETHUSDT,ANTUSDT"} {
		var items []string
		for _, s := range strings.Split(order, ",") {
			items = append(items, `{"symbol":"`+s+`","ai":true}`)
		}
		if code, out := e.post(t, `{"symbols":[`+strings.Join(items, ",")+`]}`, "http://127.0.0.1:8080", "application/json"); code != 200 {
			t.Fatalf("post = %d %s", code, out)
		}
		if got := strings.Join(e.applied, ","); got != order {
			t.Errorf("applied = %s, want %s", got, order)
		}
		body, _ := io.ReadAll(get(t, e.srv.URL+"/watchlist", "localhost:8080").Body)
		a, b, c := strings.Index(string(body), strings.Split(order, ",")[0]), strings.Index(string(body), strings.Split(order, ",")[1]), strings.Index(string(body), strings.Split(order, ",")[2])
		if !(a < b && b < c) {
			t.Errorf("GET order differs from %s: %s", order, body)
		}
	}
}
