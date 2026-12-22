// Command console serves a read-only Bybit dashboard on localhost.
package main

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/anthropics/anthropic-sdk-go/v2"

	"github.com/Arecardo/xr_crypto/internal/advisor"
	"github.com/Arecardo/xr_crypto/internal/bybit"
	"github.com/Arecardo/xr_crypto/internal/check"
	"github.com/Arecardo/xr_crypto/internal/rules"
	"github.com/Arecardo/xr_crypto/internal/watchlist"
	"github.com/Arecardo/xr_crypto/internal/web"
)

const (
	accountEvery = 10 * time.Second
)

func main() {
	symbol := strings.ToUpper(os.Getenv("SYMBOL")) // the first list entry, before the user saves one
	if symbol == "" {
		symbol = "ANTUSDT"
	}

	addr := "127.0.0.1:" + env("PORT", "8080") // localhost only

	var client *bybit.Client
	key, secret := os.Getenv("BYBIT_API_KEY"), os.Getenv("BYBIT_API_SECRET")
	if key != "" && secret != "" {
		client = bybit.NewClient(bybit.MainnetREST, key, secret)
	} else {
		log.Print("未设置 BYBIT_API_KEY / BYBIT_API_SECRET,只显示行情")
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	stream := bybit.NewStream(bybit.MainnetPublicLinear)
	market := bybit.NewClient(bybit.MainnetREST, "", "")
	watchStore := &watchlist.Store{Path: env("WATCHLIST_FILE", "data/watchlist.json"), Default: symbol}
	if list, err := watchStore.List(); err != nil {
		log.Fatal(err)
	} else {
		stream.Set(symbols(list))
	}
	account := web.NewAccount(client)
	go stream.Run(ctx)
	go account.Run(ctx, accountEvery)

	store := &rules.Store{Path: env("RULES_FILE", "data/rules.json")}
	assistant := newAssistant(watchStore.AISymbols, account.View, store, market)
	go assistant.Run(ctx)

	srv := &http.Server{Addr: addr, Handler: web.Handler(stream.Latest, account.View, assistant.View, assistant.Request, web.NewReviewer(client, store).Report, store, web.Watchlist{
		Store: watchStore,
		Verify: func(ctx context.Context, symbol string) error {
			_, err := market.Ticker(ctx, symbol)
			return err
		},
		Apply: stream.Set,
	}), ReadHeaderTimeout: 5 * time.Second}
	go func() {
		<-ctx.Done()
		srv.Close()
	}()
	log.Printf("控制台: http://%s", addr)
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatal(err)
	}
}

func env(name, fallback string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return fallback
}

// newAssistant wires the scheduled suggestions. Claude credentials are read by
// the SDK from the environment (ANTHROPIC_API_KEY).
func newAssistant(watch func() ([]string, error), account func() web.AccountView, store *rules.Store, market *bybit.Client) *advisor.Advisor {
	times, err := advisor.ParseTimes(env("ADVICE_TIMES", "08:00,14:00,20:00"))
	if err != nil {
		log.Fatalf("ADVICE_TIMES: %v", err)
	}
	model := env("ADVICE_MODEL", advisor.DefaultModel)
	current := func() advisor.Account {
		v := account()
		a := advisor.Account{
			Configured: v.Configured,
			Positions:  v.Positions.Data, PositionsAt: v.Positions.UpdatedAt, PositionsError: v.Positions.Error,
			Funding: v.Funding.Data, FundingAt: v.Funding.UpdatedAt, FundingError: v.Funding.Error,
			WalletAt: v.Wallet.UpdatedAt, WalletError: v.Wallet.Error,
			Orders: v.Orders.Data, OrdersAt: v.Orders.UpdatedAt, OrdersError: v.Orders.Error,
		}
		if !v.Wallet.UpdatedAt.IsZero() {
			a.Wallet = &v.Wallet.Data
		}
		return a
	}
	return advisor.New(advisor.Config{
		Times: times,
		Path:  env("ADVICE_FILE", "data/advice.json"),
		Gather: advisor.NewGather(market, watch, store.Text, func() []check.Result {
			return web.Checks(store, account(), time.Now()).Results
		}, current, time.Now),
		PriceAt: market.PriceAt,
		Analyst: advisor.NewClaude(anthropic.NewClient(), model),
	})
}

func symbols(list []watchlist.Entry) []string {
	out := make([]string, len(list))
	for i, e := range list {
		out[i] = e.Symbol
	}
	return out
}
