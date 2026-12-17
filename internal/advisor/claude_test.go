package advisor

import (
	"context"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/anthropics/anthropic-sdk-go/v2"
	"github.com/anthropics/anthropic-sdk-go/v2/option"

	"github.com/Arecardo/xr_crypto/internal/bybit"
)

// fakeClaude replies with one text block holding reply and records the request.
func fakeClaude(t *testing.T, stopReason, reply string, request *string, header *http.Header) Analyst {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if request != nil {
			*request, *header = string(body), r.Header.Clone()
		}
		text, _ := json.Marshal(reply)
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"id":"msg_1","type":"message","role":"assistant","model":"claude-opus-5-5","stop_reason":"`+stopReason+
			`","content":[{"type":"text","text":`+string(text)+`}],"usage":{"input_tokens":1,"output_tokens":1}}`)
	}))
	t.Cleanup(srv.Close)
	client := anthropic.NewClient(option.WithBaseURL(srv.URL), option.WithAPIKey("test-key"), option.WithMaxRetries(0))
	return NewClaude(client, DefaultModel)
}

var held = Snapshot{PositionsKnown: true, Positions: []bybit.Position{{Symbol: "BTCUSDT", Side: "Buy", Size: "1"}},
	Markets: []Market{{Ticker: bybit.Ticker{Symbol: "ANTUSDT"}}, {Ticker: bybit.Ticker{Symbol: "BTCUSDT"}}}}

const goodReply = `{"summary":"ok","items":[{"symbol":"BTCUSDT","action":"持有","reason":"r","levels":"l","risk":"k"},{"symbol":"ANTUSDT","action":"观望","reason":"r","levels":"l","risk":"k"}]}`

func withRules() Snapshot {
	s := held
	s.Rules = "只设了20倍"
	s.Orders = []bybit.Order{{Symbol: "BTCUSDT", TriggerPrice: "TRIGGER-9"}}
	return s
}

func TestClaudeRequestAndParse(t *testing.T) {
	var request string
	var header http.Header
	advice, model, err := fakeClaude(t, "end_turn", goodReply, &request, &header)(context.Background(), withRules())
	if err != nil {
		t.Fatal(err)
	}
	if model != "claude-opus-5-5" || advice.Summary != "ok" || len(advice.Items) != 2 || advice.Items[0].Action != "持有" {
		t.Errorf("model %s advice %+v", model, advice)
	}
	for _, want := range []string{`positionsKnown`, `只设了20倍`, `TRIGGER-9`, `"model":"claude-opus-5-5"`, `"fallbacks":"default"`, `"json_schema"`, `"effort":"high"`, `BTCUSDT`} {
		if !strings.Contains(request, want) {
			t.Errorf("request lacks %s", want)
		}
	}
	if !strings.Contains(header.Get("anthropic-beta"), "server-side-fallback-2026-07-01") {
		t.Errorf("beta header = %q", header.Get("anthropic-beta"))
	}
}

func TestClaudeRejectsBadReplies(t *testing.T) {
	for name, tc := range map[string]struct{ stop, reply, want string }{
		"refusal":          {"refusal", "", "拒绝"},
		"truncated":        {"max_tokens", `{"summary":"o`, "截断"},
		"not json":         {"end_turn", "buy!", "解析"},
		"no summary":       {"end_turn", strings.Replace(goodReply, `"ok"`, `""`, 1), "缺少总评"},
		"no items":         {"end_turn", `{"summary":"s","items":[]}`, "缺少建议"},
		"missing position": {"end_turn", `{"summary":"s","items":[{"symbol":"ANTUSDT","action":"观望","reason":"r","levels":"l","risk":"k"}]}`, "BTCUSDT"},
		"wrong action":     {"end_turn", strings.Replace(goodReply, "持有", "开多", 1), "动作"},
	} {
		_, _, err := fakeClaude(t, tc.stop, tc.reply, nil, nil)(context.Background(), held)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
}

func TestClaudeLogsRejectedReply(t *testing.T) {
	var out strings.Builder
	log.SetOutput(&out)
	defer log.SetOutput(os.Stderr)
	fakeClaude(t, "end_turn", `{"summary":"s","items":[]}`, nil, nil)(context.Background(), held)
	for _, want := range []string{`{"summary":"s","items":[]}`, "end_turn", "msg_1"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("log lacks %s: %s", want, out.String())
		}
	}
}
