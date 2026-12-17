package bybit

import (
	"context"
	"net/http"
	"net/http/httptest"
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
