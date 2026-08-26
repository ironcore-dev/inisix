package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"go.moehl.dev/ironcore/inisix"
)

func main() {
	err := Main()
	if err != nil {
		fmt.Fprintf(os.Stderr, "inisix: %s\n", err.Error())
		os.Exit(1)
	}
}

func Main() error {
	ctx, cancel := context.WithCancelCause(context.Background())

	signals := make(chan os.Signal, 1)
	signal.Notify(signals, syscall.SIGTERM, syscall.SIGINT)
	go func() {
		sig := <-signals
		cancel(fmt.Errorf("received signal %s, shutting down", sig.String()))
	}()

	dhcp6Server := &inisix.DHCP6Server{}
	err := dhcp6Server.Run(ctx)
	if err != nil {
		return err
	}

	slog.Info("started DHCP6 server")

	<-ctx.Done()
	return ctx.Err()
}
