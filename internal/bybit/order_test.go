package bybit

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestOpenOrdersPaginatesWithEncodedCursor(t *testing.T) {
	var cursors []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if r.Method != http.MethodGet || r.URL.Path != "/v5/order/realtime" || q.Get("category") != "linear" || q.Get("settleCoin") != "USDT" {
			t.Errorf("%s %s", r.Method, r.URL)
		}
		cursors = append(cursors, q.Get("cursor"))
		if q.Get("cursor") == "" {
			io.WriteString(w, `{"retCode":0,"result":{"list":[{"symbol":"ANTUSDT","side":"Buy","stopOrderType":"StopLoss","triggerPrice":"2.5","reduceOnly":true}],"nextPageCursor":"page%3Dabc%2C1"}}`)
			return
		}
		io.WriteString(w, `{"retCode":0,"result":{"list":[{"symbol":"BTCUSDT","price":"100","qty":"1"}],"nextPageCursor":""}}`)
	}))
	defer srv.Close()
	orders, err := NewClient(srv.URL, "k", "s").OpenOrders(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(orders) != 2 || orders[0].StopOrderType != "StopLoss" || orders[0].TriggerPrice != "2.5" || !orders[0].ReduceOnly || orders[1].Price != "100" {
		t.Errorf("orders = %+v", orders)
	}
	if len(cursors) != 2 || cursors[1] != "page=abc,1" {
		t.Errorf("cursor must be sent decoded once: %q", cursors)
	}
}

func TestPositionsCarryStops(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"retCode":0,"result":{"list":[{"symbol":"ANTUSDT","size":"1","takeProfit":"1.5","stopLoss":"2.5","trailingStop":"0.1"}]}}`)
	}))
	defer srv.Close()
	p, err := NewClient(srv.URL, "k", "s").Positions(context.Background())
	if err != nil || len(p) != 1 || p[0].TakeProfit != "1.5" || p[0].StopLoss != "2.5" || p[0].TrailingStop != "0.1" {
		t.Errorf("%+v %v", p, err)
	}
}

func TestPriceAt(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if q.Get("interval") != "1" || q.Get("start") != "120000" || q.Get("end") != "120000" {
			t.Errorf("query = %s", r.URL.RawQuery)
		}
		io.WriteString(w, `{"retCode":0,"result":{"list":[["120000","7.5","8","7","7.8","1"]]}}`)
	}))
	defer srv.Close()
	got, err := NewClient(srv.URL, "", "").PriceAt(context.Background(), "ANTUSDT", time.UnixMilli(159000))
	if err != nil || got != 7.5 {
		t.Errorf("got %v %v", got, err)
	}
}
