// Package web serves the local console.
package web

import (
	"context"
	"sync"
	"time"

	"github.com/Arecardo/xr_crypto/internal/bybit"
)

// Section is one block of the page. Data and UpdatedAt describe the last success;
// Error is set while the latest refresh is failing.
type Section[T any] struct {
	Data      T         `json:"data"`
	Error     string    `json:"error"`
	UpdatedAt time.Time `json:"updatedAt"`
}

func (s *Section[T]) set(data T, err error) {
	if err != nil {
		s.Error = err.Error()
		return
	}
	*s = Section[T]{Data: data, UpdatedAt: time.Now()}
}

type AccountView struct {
	Configured bool                         `json:"configured"`
	Wallet     Section[bybit.Wallet]        `json:"wallet"`
	Funding    Section[[]bybit.FundingCoin] `json:"funding"`
	Positions  Section[[]bybit.Position]    `json:"positions"`
	Orders     Section[[]bybit.Order]       `json:"orders"`
}

// Account polls the account endpoints. A nil client means no API key.
type Account struct {
	client   *bybit.Client
	verified bool // key confirmed read-only; only touched by Refresh

	mu   sync.Mutex
	view AccountView
}

func NewAccount(client *bybit.Client) *Account {
	return &Account{client: client, view: AccountView{Configured: client != nil}}
}

func (a *Account) View() AccountView {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.view
}

func (a *Account) update(f func(*AccountView)) {
	a.mu.Lock()
	defer a.mu.Unlock()
	f(&a.view)
}

// Run refreshes immediately and then every interval until ctx is done.
func (a *Account) Run(ctx context.Context, interval time.Duration) {
	if a.client == nil {
		return
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		a.Refresh(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// Refresh must not be called concurrently with itself.
func (a *Account) Refresh(ctx context.Context) {
	if a.client == nil {
		return
	}
	if !a.verified {
		if err := a.client.CheckReadOnly(ctx); err != nil {
			a.update(func(v *AccountView) {
				v.Wallet.Error, v.Funding.Error, v.Positions.Error, v.Orders.Error = err.Error(), err.Error(), err.Error(), err.Error()
			})
			return
		}
		a.verified = true
	}
	wallet, err := a.client.UnifiedWallet(ctx)
	a.update(func(v *AccountView) { v.Wallet.set(wallet, err) })
	funding, err := a.client.FundingCoins(ctx)
	a.update(func(v *AccountView) { v.Funding.set(funding, err) })
	positions, err := a.client.Positions(ctx)
	a.update(func(v *AccountView) { v.Positions.set(positions, err) })
	orders, err := a.client.OpenOrders(ctx)
	a.update(func(v *AccountView) { v.Orders.set(orders, err) })
}
