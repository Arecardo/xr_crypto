// Package rules holds the trading rules the user sets for themselves. Nothing
// enforces them: package check reports on them and the model is told them.
package rules

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"
)

const (
	maxCustom = 20
	maxRunes  = 200
)

// definition is a built-in rule; "{}" in Template stands for its value.
type definition struct {
	ID, Category, Template string
	Default, Min, Max      float64 // Max 0 means the rule has no value
	Integer                bool
}

var definitions = []definition{
	{ID: "leverage", Category: "仓位与杠杆", Template: "杠杆不超过 {} 倍", Default: 20, Min: 1, Max: 100},
	{ID: "stop_required", Category: "止损与风险", Template: "每笔都有止损,开仓时就挂上"},
	{ID: "loss_per_trade", Category: "止损与风险", Template: "单笔打到止损时,亏损不超过账户权益的 {}%", Default: 2, Min: 0.1, Max: 100},
	{ID: "stop_before_liq", Category: "止损与风险", Template: "强平价要远于止损价,保证先触发止损"},
	{ID: "no_add_losing", Category: "交易纪律", Template: "亏损中不加仓"},
	{ID: "opens_per_day", Category: "交易纪律", Template: "每天最多开仓 {} 次", Default: 3, Min: 1, Max: 100, Integer: true},
	{ID: "daily_loss", Category: "交易纪律", Template: "当天亏损达到权益的 {}% 就停止开新仓", Default: 5, Min: 0.1, Max: 100},
}

type Setting struct {
	Enabled bool    `json:"enabled"`
	Value   float64 `json:"value"`
}

type Custom struct {
	Text    string `json:"text"`
	Enabled bool   `json:"enabled"`
}

// Settings is what the user can change, and what is stored.
type Settings struct {
	Rules  map[string]Setting `json:"rules"`
	Custom []Custom           `json:"custom"`
}

type Rule struct {
	ID       string  `json:"id"`
	Category string  `json:"category"`
	Template string  `json:"template"`
	Enabled  bool    `json:"enabled"`
	Value    float64 `json:"value"`
	Min      float64 `json:"min"`
	Max      float64 `json:"max"`
	Integer  bool    `json:"integer"`
}

type View struct {
	Rules  []Rule   `json:"rules"`
	Custom []Custom `json:"custom"`
}

// Store keeps the settings in a JSON file. A missing file means the defaults.
type Store struct {
	Path string
	mu   sync.Mutex
}

func (s *Store) View() (View, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var saved Settings
	data, err := os.ReadFile(s.Path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return View{}, fmt.Errorf("读取交易规则失败: %w", err)
	default:
		if err := json.Unmarshal(data, &saved); err != nil {
			return View{}, fmt.Errorf("交易规则文件损坏(%s): %w", s.Path, err)
		}
	}
	v := View{Custom: append([]Custom{}, saved.Custom...)}
	for _, d := range definitions {
		set, ok := saved.Rules[d.ID]
		if !ok {
			set = Setting{Enabled: true, Value: d.Default}
		}
		v.Rules = append(v.Rules, Rule{ID: d.ID, Category: d.Category, Template: d.Template,
			Enabled: set.Enabled, Value: set.Value, Min: d.Min, Max: d.Max, Integer: d.Integer})
	}
	return v, nil
}

// Text is the rule with its value filled in.
func (r Rule) Text() string {
	return strings.Replace(r.Template, "{}", strconv.FormatFloat(r.Value, 'f', -1, 64), 1)
}

// Text lists the enabled rules, numbered, for the model.
func (s *Store) Text() (string, error) {
	v, err := s.View()
	if err != nil {
		return "", err
	}
	var lines []string
	add := func(text string) { lines = append(lines, fmt.Sprintf("%d. %s", len(lines)+1, text)) }
	for _, r := range v.Rules {
		if r.Enabled {
			add(r.Text())
		}
	}
	for _, c := range v.Custom {
		if c.Enabled {
			add(c.Text)
		}
	}
	return strings.Join(lines, "\n"), nil
}

// Save validates everything before writing anything.
func (s *Store) Save(in Settings) error {
	for id, set := range in.Rules {
		if err := checkValue(id, set.Value); err != nil {
			return err
		}
	}
	if len(in.Custom) > maxCustom {
		return fmt.Errorf("自定义规则最多 %d 条", maxCustom)
	}
	custom := make([]Custom, len(in.Custom))
	for i, c := range in.Custom {
		c.Text = strings.Join(strings.Fields(c.Text), " ") // one line each
		if c.Text == "" || utf8.RuneCountInString(c.Text) > maxRunes {
			return fmt.Errorf("自定义规则不能为空,且不超过 %d 字", maxRunes)
		}
		custom[i] = c
	}
	in.Custom = custom

	s.mu.Lock()
	defer s.mu.Unlock()
	data, err := json.MarshalIndent(in, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(s.Path), 0o700); err != nil {
		return err
	}
	tmp := s.Path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.Path)
}

func checkValue(id string, value float64) error {
	for _, d := range definitions {
		if d.ID != id {
			continue
		}
		if d.Max == 0 {
			return nil
		}
		// The negated form also rejects NaN.
		if !(value >= d.Min && value <= d.Max) || (d.Integer && value != math.Trunc(value)) {
			kind := "数值"
			if d.Integer {
				kind = "整数"
			}
			return fmt.Errorf("%s: 请填 %g 到 %g 之间的%s", strings.Replace(d.Template, "{}", "N", 1), d.Min, d.Max, kind)
		}
		return nil
	}
	return fmt.Errorf("未知的规则: %s", id)
}
