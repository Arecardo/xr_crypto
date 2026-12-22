package web

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Arecardo/xr_crypto/internal/advisor"
	"github.com/Arecardo/xr_crypto/internal/bybit"
	"github.com/Arecardo/xr_crypto/internal/review"
	"github.com/Arecardo/xr_crypto/internal/rules"
)

func reviewExchange(t *testing.T, readOnly int, fills *atomic.Int32, failing *atomic.Bool) *bybit.Client {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v5/user/query-api":
			fmt.Fprintf(w, `{"retCode":0,"result":{"readOnly":%d}}`, readOnly)
		case "/v5/execution/list":
			fills.Add(1)
			if failing.Load() {
				w.Write([]byte(`{"retCode":10006,"retMsg":"rate limit"}`))
				return
			}
			w.Write([]byte(`{"retCode":0,"result":{"list":[]}}`))
		case "/v5/position/closed-pnl":
			fmt.Fprintf(w, `{"retCode":0,"result":{"list":[{"symbol":"ANTUSDT","orderId":"a","closedPnl":"1","updatedTime":"%d"}]}}`, time.Now().UnixMilli())
		default:
			t.Errorf("path = %s", r.URL.Path)
		}
	}))
	t.Cleanup(srv.Close)
	return bybit.NewClient(srv.URL, "k", "s")
}

func testReviewer(t *testing.T, client *bybit.Client) *Reviewer {
	return NewReviewer(client, &rules.Store{Path: filepath.Join(t.TempDir(), "r.json")})
}

func TestReviewFetchesOnceAndCaches(t *testing.T) {
	var fills atomic.Int32
	var failing atomic.Bool
	rv := testReviewer(t, reviewExchange(t, 1, &fills, &failing))
	clock := time.Date(2026, 12, 23, 12, 0, 0, 0, time.Local)
	rv.now = func() time.Time { return clock }

	// A failure is not cached.
	failing.Store(true)
	if _, err := rv.Report(context.Background(), 7); err == nil {
		t.Fatal("failure not reported")
	}
	failing.Store(false)
	fills.Store(0)
	for _, days := range []int{7, 30, 7} {
		if r, err := rv.Report(context.Background(), days); err != nil || r.Days != days {
			t.Fatalf("%+v %v", r, err)
		}
	}
	once := fills.Load()
	if once < 5 || once > 6 { // 30 days in windows of 7
		t.Fatalf("fill queries = %d", once)
	}
	clock = clock.Add(6 * time.Minute)
	if _, err := rv.Report(context.Background(), 7); err != nil || fills.Load() != 2*once {
		t.Errorf("not refreshed: %d %v", fills.Load(), err)
	}
}

func TestReviewNeedsAReadOnlyKey(t *testing.T) {
	var fills atomic.Int32
	var failing atomic.Bool
	if _, err := testReviewer(t, reviewExchange(t, 0, &fills, &failing)).Report(context.Background(), 7); err == nil || fills.Load() != 0 {
		t.Errorf("queried with a writable key: %v", err)
	}
	if _, err := testReviewer(t, nil).Report(context.Background(), 7); err == nil {
		t.Error("no key accepted")
	}
}

func TestReviewEndpoint(t *testing.T) {
	asked := 0
	srv := httptest.NewServer(Handler(func() map[string]bybit.Quote { return nil }, NewAccount(nil).View,
		func() advisor.View { return advisor.View{} }, noGenerate,
		func(_ context.Context, days int) (review.Report, error) {
			asked = days
			if days == 30 {
				return review.Report{}, fmt.Errorf("查询失败")
			}
			return review.Report{Days: days}, nil
		},
		&rules.Store{Path: filepath.Join(t.TempDir(), "r.json")}, Watchlist{}))
	t.Cleanup(srv.Close)
	get := func(query string) (int, string) {
		resp, err := http.Get(srv.URL + "/review" + query)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(body)
	}
	code, body := get("")
	var r review.Report
	if code != 200 || json.Unmarshal([]byte(body), &r) != nil || r.Days != 7 || asked != 7 {
		t.Errorf("default: %d %s", code, body)
	}
	if code, body := get("?days=30"); code != 502 || !strings.Contains(body, "查询失败") {
		t.Errorf("failure: %d %s", code, body)
	}
	if code, _ := get("?days=9999"); code != 400 {
		t.Errorf("bad days: %d", code)
	}
}
