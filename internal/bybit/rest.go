// Package bybit is a read-only client for Bybit V5. It only issues GET requests.
package bybit

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

const (
	MainnetREST = "https://api.bybit.com"
	recvWindow  = "5000"
)

var ErrNotReadOnly = errors.New("API key 不是只读权限,拒绝查询账户")

type Client struct {
	baseURL, key, secret string
	http                 *http.Client
}

func NewClient(baseURL, key, secret string) *Client {
	return &Client{baseURL: baseURL, key: key, secret: secret, http: &http.Client{Timeout: 10 * time.Second}}
}

func Sign(secret, timestamp, key, recvWindow, query string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(timestamp + key + recvWindow + query))
	return hex.EncodeToString(mac.Sum(nil))
}

func (c *Client) get(ctx context.Context, path string, params url.Values, result any) error {
	query := params.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+path+"?"+query, nil)
	if err != nil {
		return err
	}
	if c.key != "" { // market data is public
		ts := strconv.FormatInt(time.Now().UnixMilli(), 10)
		req.Header.Set("X-BAPI-API-KEY", c.key)
		req.Header.Set("X-BAPI-TIMESTAMP", ts)
		req.Header.Set("X-BAPI-RECV-WINDOW", recvWindow)
		req.Header.Set("X-BAPI-SIGN", Sign(c.secret, ts, c.key, recvWindow, query))
	}

	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	defer resp.Body.Close()

	var env struct {
		RetCode int             `json:"retCode"`
		RetMsg  string          `json:"retMsg"`
		Result  json.RawMessage `json:"result"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&env); err != nil {
		return fmt.Errorf("%s: HTTP %d, 响应无法解析: %w", path, resp.StatusCode, err)
	}
	if env.RetCode != 0 {
		return fmt.Errorf("%s: retCode %d: %s", path, env.RetCode, env.RetMsg)
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s: HTTP %d", path, resp.StatusCode)
	}
	if err := json.Unmarshal(env.Result, result); err != nil {
		return fmt.Errorf("%s: 响应无法解析: %w", path, err)
	}
	return nil
}
