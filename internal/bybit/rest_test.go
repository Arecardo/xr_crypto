package bybit

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func fakeAPI(t *testing.T, h func(r *http.Request) string) *Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("method = %s, want GET", r.Method)
		}
		if r.Header.Get("X-BAPI-SIGN") == "" || r.Header.Get("X-BAPI-API-KEY") != "testkey" {
			t.Errorf("missing auth headers")
		}
		io.WriteString(w, h(r))
	}))
	t.Cleanup(srv.Close)
	return NewClient(srv.URL, "testkey", "testsecret")
}

func TestSign(t *testing.T) {
	got := Sign("testsecret", "1700000000000", "testkey", "5000", "category=linear&settleCoin=USDT")
	want := "a81f5536f55e5c748e179a26ff5bfa56e957740ec7c59616ff942a944a58a69d"
	if got != want {
		t.Fatalf("Sign = %s, want %s", got, want)
	}
}

func TestCheckReadOnly(t *testing.T) {
	for _, tc := range []struct {
		body string
		ok   bool
	}{
		{`{"retCode":0,"result":{"readOnly":1}}`, true},
		{`{"retCode":0,"result":{"readOnly":0}}`, false},
		{`{"retCode":0,"result":{}}`, false},
	} {
		c := fakeAPI(t, func(r *http.Request) string {
			if r.URL.Path != "/v5/user/query-api" {
				t.Errorf("path = %s", r.URL.Path)
			}
			return tc.body
		})
		err := c.CheckReadOnly(context.Background())
		if tc.ok && err != nil {
			t.Errorf("%s: unexpected %v", tc.body, err)
		}
		if !tc.ok && !errors.Is(err, ErrNotReadOnly) {
			t.Errorf("%s: err = %v, want ErrNotReadOnly", tc.body, err)
		}
	}
}

func TestRetCodeError(t *testing.T) {
	c := fakeAPI(t, func(*http.Request) string { return `{"retCode":10003,"retMsg":"API key is invalid."}` })
	_, err := c.Positions(context.Background())
	if err == nil {
		t.Fatal("want error")
	}
	msg := err.Error()
	if !strings.Contains(msg, "10003") || !strings.Contains(msg, "API key is invalid.") {
		t.Errorf("error lacks cause: %s", msg)
	}
	if strings.Contains(msg, "testkey") || strings.Contains(msg, "testsecret") {
		t.Errorf("error leaks credentials: %s", msg)
	}
}

func TestPositionsPaginates(t *testing.T) {
	c := fakeAPI(t, func(r *http.Request) string {
		q := r.URL.Query()
		if q.Get("category") != "linear" || q.Get("settleCoin") != "USDT" || q.Get("limit") != "200" {
			t.Errorf("query = %s", r.URL.RawQuery)
		}
		if q.Get("cursor") == "" {
			return `{"retCode":0,"result":{"list":[{"symbol":"BTCUSDT","side":"Buy","size":"0.01"}],"nextPageCursor":"p2"}}`
		}
		return `{"retCode":0,"result":{"list":[{"symbol":"ANTUSDT","side":"Sell","size":"2","avgPrice":"130","markPrice":"133","positionValue":"260","unrealisedPnl":"-6","leverage":"3","liqPrice":""},{"symbol":"ETHUSDT","side":"","size":"0"}],"nextPageCursor":""}}`
	})
	got, err := c.Positions(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("len = %d, want 2: %+v", len(got), got)
	}
	want := Position{Symbol: "ANTUSDT", Side: "Sell", Size: "2", AvgPrice: "130", MarkPrice: "133", PositionValue: "260", UnrealisedPnl: "-6", Leverage: "3"}
	if got[1] != want {
		t.Errorf("got %+v, want %+v", got[1], want)
	}
}

func TestWalletAndFundingParse(t *testing.T) {
	c := fakeAPI(t, func(r *http.Request) string {
		switch {
		case r.URL.Path == "/v5/account/wallet-balance" && r.URL.Query().Get("accountType") == "UNIFIED":
			return `{"retCode":0,"result":{"list":[{"totalEquity":"100","totalAvailableBalance":"80","totalWalletBalance":"99","totalPerpUPL":"1","coin":[{"coin":"USDT","equity":"100","walletBalance":"99","usdValue":"100","unrealisedPnl":"1"}]}]}}`
		case r.URL.Path == "/v5/asset/transfer/query-account-coins-balance" && r.URL.Query().Get("accountType") == "FUND":
			return `{"retCode":0,"result":{"balance":[{"coin":"USDT","walletBalance":"5","transferBalance":"4"}]}}`
		}
		t.Errorf("unexpected %s", r.URL)
		return `{}`
	})
	w, err := c.UnifiedWallet(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if w.TotalEquity != "100" || w.AvailableBalance != "80" || w.WalletBalance != "99" || w.PerpUPL != "1" {
		t.Errorf("totals = %+v", w)
	}
	if len(w.Coins) != 1 || w.Coins[0] != (Coin{Coin: "USDT", Equity: "100", WalletBalance: "99", USDValue: "100", UnrealisedPnl: "1"}) {
		t.Errorf("coins = %+v", w.Coins)
	}
	f, err := c.FundingCoins(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(f) != 1 || f[0] != (FundingCoin{Coin: "USDT", WalletBalance: "5", TransferBalance: "4"}) {
		t.Errorf("funding = %+v", f)
	}
}
