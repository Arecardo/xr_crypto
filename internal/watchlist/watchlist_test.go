package watchlist

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func store(t *testing.T) *Store {
	t.Helper()
	return &Store{Path: filepath.Join(t.TempDir(), "w.json"), Default: "ANTUSDT"}
}

func TestMissingFileIsTheDefault(t *testing.T) {
	list, err := store(t).List()
	if err != nil || len(list) != 1 || list[0] != (Entry{"ANTUSDT", true}) {
		t.Fatalf("list = %+v, %v", list, err)
	}
}

func TestSaveAndAISymbols(t *testing.T) {
	s := store(t)
	in := []Entry{{"BTCUSDT", true}, {"1000PEPEUSDT", false}, {"ETHUSDT", true}}
	if err := s.Save(in); err != nil {
		t.Fatal(err)
	}
	list, err := s.List()
	if err != nil || len(list) != 3 || list[1] != in[1] {
		t.Fatalf("list = %+v, %v", list, err)
	}
	ai, err := s.AISymbols()
	if err != nil || strings.Join(ai, ",") != "BTCUSDT,ETHUSDT" {
		t.Errorf("ai = %v, %v", ai, err)
	}
	if info, _ := os.Stat(s.Path); info.Mode().Perm() != 0o600 {
		t.Errorf("mode = %v", info.Mode())
	}
}

func TestSaveRejects(t *testing.T) {
	many := make([]Entry, 11)
	for i := range many {
		many[i] = Entry{Symbol: string(rune('A'+i)) + "BCUSDT"}
	}
	for name, in := range map[string][]Entry{
		"empty":     {},
		"too many":  many,
		"duplicate": {{"BTCUSDT", true}, {"BTCUSDT", false}},
		"lowercase": {{"btcusdt", true}},
		"not usdt":  {{"BTCPERP", true}},
		"junk":      {{"BTC/USDT?x=1", true}},
	} {
		s := store(t)
		if err := s.Save(in); err == nil {
			t.Errorf("%s: saved", name)
		}
		if _, err := os.Stat(s.Path); err == nil {
			t.Errorf("%s: wrote a file", name)
		}
	}
}

func TestCorruptFileIsAnError(t *testing.T) {
	s := store(t)
	os.WriteFile(s.Path, []byte("{nope"), 0o600)
	if _, err := s.List(); err == nil || !strings.Contains(err.Error(), s.Path) {
		t.Errorf("err = %v", err)
	}
}
