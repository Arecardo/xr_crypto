package rules

import (
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func store(t *testing.T) *Store {
	return &Store{Path: filepath.Join(t.TempDir(), "data", "rules.json")}
}

func rule(v View, id string) Rule {
	for _, r := range v.Rules {
		if r.ID == id {
			return r
		}
	}
	return Rule{}
}

func TestDefaults(t *testing.T) {
	s := store(t)
	v, err := s.View()
	if err != nil || len(v.Rules) != 7 || len(v.Custom) != 0 {
		t.Fatalf("%+v %v", v, err)
	}
	if r := rule(v, "leverage"); !r.Enabled || r.Value != 20 || r.Category != "仓位与杠杆" {
		t.Errorf("leverage = %+v", r)
	}
	text, _ := s.Text()
	for _, want := range []string{"杠杆不超过 20 倍", "不超过账户权益的 2%", "每天最多开仓 3 次", "权益的 5%"} {
		if !strings.Contains(text, want) {
			t.Errorf("text lacks %s: %s", want, text)
		}
	}
}

func TestSaveAndReload(t *testing.T) {
	s := store(t)
	err := s.Save(Settings{
		Rules:  map[string]Setting{"leverage": {Enabled: true, Value: 15}, "opens_per_day": {Enabled: false, Value: 5}},
		Custom: []Custom{{Text: "  周末不开仓\n ", Enabled: true}, {Text: "停用的", Enabled: false}},
	})
	if err != nil {
		t.Fatal(err)
	}
	again := &Store{Path: s.Path}
	v, _ := again.View()
	if rule(v, "leverage").Value != 15 || rule(v, "opens_per_day").Enabled || rule(v, "daily_loss").Value != 5 {
		t.Errorf("view = %+v", v)
	}
	text, _ := again.Text()
	if !strings.Contains(text, "杠杆不超过 15 倍") || !strings.Contains(text, "周末不开仓") || strings.Contains(text, "开仓 5 次") || strings.Contains(text, "停用的") {
		t.Errorf("text = %s", text)
	}
}

func TestSaveRejectsBadInput(t *testing.T) {
	s := store(t)
	for name, in := range map[string]Settings{
		"unknown":    {Rules: map[string]Setting{"nope": {}}},
		"too big":    {Rules: map[string]Setting{"leverage": {Value: 500}}},
		"zero":       {Rules: map[string]Setting{"daily_loss": {Value: 0}}},
		"nan":        {Rules: map[string]Setting{"leverage": {Value: math.NaN()}}},
		"fraction":   {Rules: map[string]Setting{"opens_per_day": {Value: 2.5}}},
		"empty text": {Custom: []Custom{{Text: "  "}}},
		"long text":  {Custom: []Custom{{Text: strings.Repeat("长", 201)}}},
		"too many":   {Custom: make([]Custom, 21)},
	} {
		if err := s.Save(in); err == nil {
			t.Errorf("%s: saved", name)
		}
	}
	if _, err := os.Stat(s.Path); err == nil {
		t.Error("rejected input must not write")
	}
}

func TestCorruptFileIsAnError(t *testing.T) {
	s := store(t)
	os.MkdirAll(filepath.Dir(s.Path), 0o700)
	os.WriteFile(s.Path, []byte("{broken"), 0o600)
	if _, err := s.Text(); err == nil {
		t.Error("corrupt rules must not read as defaults")
	}
}
