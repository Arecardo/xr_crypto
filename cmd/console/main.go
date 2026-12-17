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

	"github.com/Arecardo/xr_crypto/internal/bybit"
	"github.com/Arecardo/xr_crypto/internal/web"
)

const (
	addr         = "127.0.0.1:8080"
	accountEvery = 10 * time.Second
)

func main() {
	symbol := strings.ToUpper(os.Getenv("SYMBOL"))
	if symbol == "" {
		symbol = "ANTUSDT"
	}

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

	srv := &http.Server{Addr: addr, Handler: web.Handler(stream.Latest, account.View), ReadHeaderTimeout: 5 * time.Second}
	go func() {
		<-ctx.Done()
		srv.Close()
	}()
	log.Printf("控制台: http://%s (%s)", addr, symbol)
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatal(err)
	}
}
