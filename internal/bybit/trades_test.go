package bybit

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"
)

func TestTradesSinceStart(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if r.Method != http.MethodGet || q.Get("startTime") != "1700000000000" || q.Get("category") != "linear" {
			t.Errorf("request = %s %s", r.Method, r.URL)
		}
		switch r.URL.Path {
		case "/v5/execution/list":
			if q.Get("cursor") == "" {
				w.Write([]byte(`{"retCode":0,"result":{"list":[{"symbol":"ANTUSDT","side":"Sell","orderId":"a","execPrice":"10","execQty":"2","closedSize":"0","execType":"Trade","execTime":"1700000000001"}],"nextPageCursor":"p%3A2"}}`))
				return
			}
			if q.Get("cursor") != "p:2" {
				t.Errorf("cursor = %q", q.Get("cursor"))
			}
			w.Write([]byte(`{"retCode":0,"result":{"list":[{"symbol":"ANTUSDT","orderId":"b"}],"nextPageCursor":""}}`))
		case "/v5/position/closed-pnl":
			w.Write([]byte(`{"retCode":0,"result":{"list":[{"symbol":"ANTUSDT","orderId":"c","closedPnl":"-1.5","avgEntryPrice":"11"}]}}`))
		default:
			t.Errorf("path = %s", r.URL.Path)
		}
	}))
	defer srv.Close()
	c := NewClient(srv.URL, "k", "s")
	since := time.UnixMilli(1700000000000)

	ex, err := c.Executions(context.Background(), since)
	if err != nil || len(ex) != 2 || ex[0].ExecPrice != "10" || ex[0].OrderID != "a" {
		t.Fatalf("executions = %+v, %v", ex, err)
	}
	closed, err := c.ClosedPnl(context.Background(), since)
	if err != nil || len(closed) != 1 || closed[0].ClosedPnl != "-1.5" || closed[0].AvgEntryPrice != "11" {
		t.Fatalf("closed = %+v, %v", closed, err)
	}
}

// Bybit answers at most 7 days per query, so longer history is fetched in pieces.
func TestHistoryIsFetchedInSevenDayWindows(t *testing.T) {
	var windows [][2]int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		start, _ := strconv.ParseInt(q.Get("startTime"), 10, 64)
		end, _ := strconv.ParseInt(q.Get("endTime"), 10, 64)
		if r.URL.Path == "/v5/execution/list" {
			windows = append(windows, [2]int64{start, end})
			if q.Get("settleCoin") != "USDT" {
				t.Errorf("settleCoin missing: %s", r.URL)
			}
		}
		fmt.Fprintf(w, `{"retCode":0,"result":{"list":[{"orderId":"%d"}]}}`, start)
	}))
	defer srv.Close()
	from := time.UnixMilli(1700000000000)
	to := from.Add(16 * 24 * time.Hour)
	ex, closed, err := NewClient(srv.URL, "k", "s").History(context.Background(), from, to)
	if err != nil || len(ex) != 3 || len(closed) != 3 {
		t.Fatalf("%d %d %v", len(ex), len(closed), err)
	}
	const week = int64(7 * 24 * time.Hour / time.Millisecond)
	next := from.UnixMilli()
	for _, w := range windows {
		if w[0] != next || w[1] < w[0] || w[1]-w[0] >= week {
			t.Errorf("windows = %v", windows)
		}
		next = w[1] + 1
	}
	if next != to.UnixMilli()+1 {
		t.Errorf("windows stop at %d: %v", next-1, windows)
	}
}

func TestHistoryFailsAsAWhole(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls++; calls > 2 {
			w.Write([]byte(`{"retCode":10006,"retMsg":"rate limit"}`))
			return
		}
		w.Write([]byte(`{"retCode":0,"result":{"list":[{"orderId":"a"}]}}`))
	}))
	defer srv.Close()
	from := time.UnixMilli(1700000000000)
	ex, closed, err := NewClient(srv.URL, "k", "s").History(context.Background(), from, from.Add(20*24*time.Hour))
	if err == nil || ex != nil || closed != nil {
		t.Fatalf("partial history returned: %v %v %v", ex, closed, err)
	}
}
