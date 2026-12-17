package bybit

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

func publicAPI(t *testing.T, h func(r *http.Request) string) *Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for name := range r.Header {
			if len(name) > 5 && name[:6] == "X-Bapi" {
				t.Errorf("public request carries %s", name)
			}
		}
		io.WriteString(w, h(r))
	}))
	t.Cleanup(srv.Close)
	return NewClient(srv.URL, "", "")
}

func TestCandlesOldestFirst(t *testing.T) {
	c := publicAPI(t, func(r *http.Request) string {
		q := r.URL.Query()
		if r.URL.Path != "/v5/market/kline" || q.Get("interval") != "60" || q.Get("limit") != "2" || q.Get("symbol") != "ANTUSDT" {
			t.Errorf("url = %s", r.URL)
		}
		return `{"retCode":0,"result":{"list":[["2000","2","3","1","2.5","10","1"],["1000","1","2","0.5","2","9","1"]]}}`
	})
	got, err := c.Candles(context.Background(), "ANTUSDT", "60", 2)
	if err != nil {
		t.Fatal(err)
	}
	want := Candle{Time: "1000", Open: "1", High: "2", Low: "0.5", Close: "2", Volume: "9"}
	if len(got) != 2 || got[0] != want || got[1].Time != "2000" {
		t.Errorf("got %+v", got)
	}
}

func TestTickerREST(t *testing.T) {
	c := publicAPI(t, func(r *http.Request) string {
		if r.URL.Query().Get("symbol") == "NOPE" {
			return `{"retCode":0,"result":{"list":[]}}`
		}
		return `{"retCode":0,"result":{"list":[{"symbol":"ANTUSDT","lastPrice":"133","fundingRate":"0.001"}]}}`
	})
	got, err := c.Ticker(context.Background(), "ANTUSDT")
	if err != nil || got.LastPrice != "133" || got.FundingRate != "0.001" {
		t.Errorf("got %+v err %v", got, err)
	}
	if _, err := c.Ticker(context.Background(), "NOPE"); err == nil {
		t.Error("unknown symbol must fail")
	}
}
