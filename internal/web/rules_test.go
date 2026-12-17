package web

import (
	"io"
	"net/http"
	"strings"
	"testing"
)

func post(t *testing.T, url, origin, contentType, body string) int {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPost, url, strings.NewReader(body))
	if origin != "" {
		req.Header.Set("Origin", origin)
	}
	req.Header.Set("Content-Type", contentType)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	return resp.StatusCode
}

func TestRulesEndpoint(t *testing.T) {
	srv := testServer(t)
	read := func() string {
		body, _ := io.ReadAll(get(t, srv.URL+"/rules", strings.TrimPrefix(srv.URL, "http://")).Body)
		return string(body)
	}
	const change = `{"rules":{"leverage":{"enabled":true,"value":12}},"custom":[]}`
	for name, tc := range map[string]struct{ origin, contentType, body string }{
		"no origin": {"", "application/json", change},
		"foreign":   {"http://evil.example", "application/json", change},
		"form post": {srv.URL, "text/plain", change},
		"bad value": {srv.URL, "application/json", `{"rules":{"leverage":{"value":999}}}`},
		"bad json":  {srv.URL, "application/json", `{`},
	} {
		if code := post(t, srv.URL+"/rules", tc.origin, tc.contentType, tc.body); code == 200 {
			t.Errorf("%s: accepted", name)
		}
	}
	if !strings.Contains(read(), `"value":20`) {
		t.Fatalf("rejected requests changed rules: %s", read())
	}
	if code := post(t, srv.URL+"/rules", srv.URL, "application/json", change); code != 200 {
		t.Fatalf("save = %d", code)
	}
	if !strings.Contains(read(), `"value":12`) {
		t.Errorf("not saved: %s", read())
	}
	if got := get(t, srv.URL+"/rules", "evil.example").StatusCode; got != 403 {
		t.Errorf("foreign host = %d", got)
	}
}
