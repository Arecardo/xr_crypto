// Package watchlist is the user's list of contracts to follow. Bybit has no
// API for its own watchlist, so the list lives in a local file.
package watchlist

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sync"
)

// Max keeps the model request, and the page, small.
const Max = 10

var symbolRe = regexp.MustCompile(`^[A-Z0-9]{2,20}USDT$`)

// Entry is one followed contract. AI says whether the model gives advice on it.
type Entry struct {
	Symbol string `json:"symbol"`
	AI     bool   `json:"ai"`
}

// Store keeps the list in a JSON file. A missing file means just Default.
type Store struct {
	Path    string
	Default string
	mu      sync.Mutex
}

func (s *Store) List() ([]Entry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	data, err := os.ReadFile(s.Path)
	if errors.Is(err, fs.ErrNotExist) {
		return []Entry{{s.Default, true}}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("读取自选列表失败: %w", err)
	}
	var list []Entry
	if err := json.Unmarshal(data, &list); err != nil {
		return nil, fmt.Errorf("自选列表文件损坏(%s): %w", s.Path, err)
	}
	return list, nil
}

// AISymbols are the contracts the model should look at.
func (s *Store) AISymbols() ([]string, error) {
	list, err := s.List()
	var out []string
	for _, e := range list {
		if e.AI {
			out = append(out, e.Symbol)
		}
	}
	return out, err
}

// Validate checks the format of one contract code.
func Validate(symbol string) error {
	if !symbolRe.MatchString(symbol) {
		return fmt.Errorf("不是 USDT 永续合约代码: %q(例如 BTCUSDT)", symbol)
	}
	return nil
}

// Save validates everything before writing anything.
func (s *Store) Save(list []Entry) error {
	if len(list) == 0 || len(list) > Max {
		return fmt.Errorf("自选合约要 1 到 %d 个", Max)
	}
	seen := map[string]bool{}
	for _, e := range list {
		switch {
		case Validate(e.Symbol) != nil:
			return Validate(e.Symbol)
		case seen[e.Symbol]:
			return fmt.Errorf("%s 重复了", e.Symbol)
		}
		seen[e.Symbol] = true
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	data, err := json.MarshalIndent(list, "", "  ")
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
