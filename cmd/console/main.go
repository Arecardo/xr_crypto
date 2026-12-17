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
	"github.com/Arecardo/xr_crypto/internal/web"
)

const (
	accountEvery = 10 * time.Second
)

func main() {
	symbol := strings.ToUpper(os.Getenv("SYMBOL"))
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

	stream := bybit.NewStream(bybit.MainnetPublicLinear, symbol)
	account := web.NewAccount(client)
	go stream.Run(ctx)
	go account.Run(ctx, accountEvery)

	store := &rules.Store{Path: env("RULES_FILE", "data/rules.json")}
	assistant := newAssistant(symbol, account.View, store)
	go assistant.Run(ctx)

	srv := &http.Server{Addr: addr, Handler: web.Handler(stream.Latest, account.View, assistant.View, store), ReadHeaderTimeout: 5 * time.Second}
	go func() {
		<-ctx.Done()
		srv.Close()
	}()
	log.Printf("控制台: http://%s (%s)", addr, symbol)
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
func newAssistant(symbol string, account func() web.AccountView, store *rules.Store) *advisor.Advisor {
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
			Funding: v.Funding.Data,
			Orders:  v.Orders.Data, OrdersAt: v.Orders.UpdatedAt, OrdersError: v.Orders.Error,
		}
		if !v.Wallet.UpdatedAt.IsZero() {
			a.Wallet = &v.Wallet.Data
		}
		return a
	}
	market := bybit.NewClient(bybit.MainnetREST, "", "")
	return advisor.New(advisor.Config{
		Times: times,
		Path:  env("ADVICE_FILE", "data/advice.json"),
		Gather: advisor.NewGather(market, symbol, store.Text, func() []check.Result {
			return web.Checks(store, account(), time.Now()).Results
		}, current, time.Now),
		PriceAt: market.PriceAt,
		Analyst: advisor.NewClaude(anthropic.NewClient(), model),
	})
}
