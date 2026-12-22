package advisor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"slices"
	"strings"
	"time"

	"github.com/anthropics/anthropic-sdk-go/v2"
)

const DefaultModel = "claude-opus-5-5"

var (
	heldActions = []string{"持有", "加仓", "减仓", "平仓"}
	flatActions = []string{"观望", "开多", "开空"}
)

const systemPrompt = `你是加密货币永续合约的交易助手,为一位个人交易者定时提供操作建议。建议只供参考,由本人决定是否下单,程序不会自动交易。

用户消息是一份 JSON 快照:持仓、未成交的挂单、账户权益,以及每个合约的最新行情、最近 72 根 1 小时 K 线和 30 根日 K 线(时间从旧到新,time 是毫秒时间戳)。

要求:
- 每个有持仓的合约给一条建议,动作只能是:持有、加仓、减仓、平仓。双向持仓时每个方向一条,理由开头写明方向。
- markets 里没有持仓的合约也给一条,动作只能是:观望、开多、开空。
- orders 是未成交的委托和条件单(含止盈止损),持仓上的 takeProfit、stopLoss、trailingStop 也是已设置的保护(空或 0 表示没有)。给价位前先看清已经挂了什么。
- rules 是用户自己定的交易规则。在 risk 里指出违反了哪条;建议本身不得违反规则。checks 是程序已经算好的内置规则检查结果(ok 通过、violated 违反、unknown 无法检查),以它为准,有违反的优先处理;unknown 和自定义规则不要猜。
- positionsKnown 为 false 表示持仓未知:按无持仓给看法,并在总评里说明没有看到持仓。
- unifiedWallet 或 fundingWallet 缺失表示没有读到最新余额:不要假设权益,并在总评里说明。
- levels 写具体价位(支撑、压力、止损等),risk 写最主要的风险,结合杠杆、强平价和仓位占权益的比例。
- 只依据快照里的数据;你看不到新闻和链上信息。把握不大就直说。
- 用简体中文,简洁。`

var schema = map[string]any{
	"type": "object", "additionalProperties": false, "required": []string{"summary", "items"},
	"properties": map[string]any{
		"summary": map[string]any{"type": "string"},
		"items": map[string]any{"type": "array", "items": map[string]any{
			"type": "object", "additionalProperties": false,
			"required": []string{"symbol", "action", "reason", "levels", "risk"},
			"properties": map[string]any{
				"symbol": map[string]any{"type": "string"},
				"action": map[string]any{"type": "string", "enum": slices.Concat(heldActions, flatActions)},
				"reason": map[string]any{"type": "string"},
				"levels": map[string]any{"type": "string"},
				"risk":   map[string]any{"type": "string"},
			},
		}},
	},
}

// NewClaude returns an Analyst backed by the Claude API.
func NewClaude(client anthropic.Client, model string) Analyst {
	return func(ctx context.Context, s Snapshot) (Advice, string, error) {
		ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
		defer cancel()

		payload, err := json.Marshal(s)
		if err != nil {
			return Advice{}, "", err
		}
		params := anthropic.BetaMessageNewParams{
			Model:     anthropic.Model(model),
			MaxTokens: 16000,
			System:    []anthropic.BetaTextBlockParam{{Text: systemPrompt}},
			Messages:  []anthropic.BetaMessageParam{anthropic.NewBetaUserMessage(anthropic.NewBetaTextBlock(string(payload)))},
			OutputConfig: anthropic.BetaOutputConfigParam{
				Effort: anthropic.BetaOutputConfigEffortHigh,
				Format: anthropic.BetaJSONOutputFormatParam{Schema: schema},
			},
		}
		if model == DefaultModel { // not every model accepts server-side fallback
			params.Betas = []anthropic.AnthropicBeta{anthropic.AnthropicBetaServerSideFallback2026_07_01}
			params.Fallbacks = anthropic.BetaFallbacksParamOfDefault()
		}
		resp, err := client.Beta.Messages.New(ctx, params)
		if err != nil {
			return Advice{}, "", fmt.Errorf("调用 Claude 失败: %w", err)
		}
		switch resp.StopReason {
		case anthropic.BetaStopReasonRefusal:
			return Advice{}, "", errors.New("Claude 拒绝了这次请求")
		case anthropic.BetaStopReasonMaxTokens:
			return Advice{}, "", errors.New("Claude 的回复被截断")
		}
		var text strings.Builder
		for _, block := range resp.Content {
			switch block.Type {
			case "fallback": // anything before it came from the model that declined
				text.Reset()
			case "text":
				text.WriteString(block.Text)
			}
		}
		advice, err := parse(text.String(), s)
		if err != nil {
			// Keep the evidence: the reply is otherwise gone.
			log.Printf("未采用的回复 (id=%s stop=%s): %s", resp.ID, resp.StopReason, text.String())
			return Advice{}, "", err
		}
		return advice, string(resp.Model), nil
	}
}

func parse(reply string, s Snapshot) (Advice, error) {
	var advice Advice
	if err := json.Unmarshal([]byte(reply), &advice); err != nil {
		return Advice{}, fmt.Errorf("无法解析 Claude 的回复: %w", err)
	}
	return advice, validate(advice, s)
}

// validate makes sure every position is covered with an action that fits it.
func validate(a Advice, s Snapshot) error {
	if a.Summary == "" {
		return errors.New("回复缺少总评")
	}
	if len(a.Items) == 0 {
		return errors.New("回复缺少建议")
	}
	held := map[string]bool{}
	for _, p := range s.Positions {
		held[p.Symbol] = true
	}
	covered := map[string]bool{}
	for _, item := range a.Items {
		allowed := flatActions
		if held[item.Symbol] {
			allowed = heldActions
		}
		if !slices.Contains(allowed, item.Action) {
			return fmt.Errorf("%s 的建议动作不合理: %s", item.Symbol, item.Action)
		}
		covered[item.Symbol] = true
	}
	for symbol := range held {
		if !covered[symbol] {
			return fmt.Errorf("回复漏掉了持仓 %s", symbol)
		}
	}
	return nil
}
