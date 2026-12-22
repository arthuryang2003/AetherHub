package main

import (
	"context"
	"log"
	"net"
	"os"
	"os/signal"
	"syscall"

	"aetherhub/core/internal/providernet"
)

func main() {
	if os.Getenv("RELAY_ENABLED") != "1" {
		log.Fatal("model egress relay not enabled")
	}
	relay, addr, err := providernet.LoadModelEgressRelay()
	if err != nil {
		log.Fatal("invalid model egress relay configuration")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	listener, err := net.Listen("tcp", addr)
	if err != nil {
		log.Fatal("cannot start model egress relay listener")
	}
	defer listener.Close()
	if err := relay.Serve(ctx, listener); err != nil && ctx.Err() == nil {
		log.Fatal("model egress relay stopped unexpectedly")
	}
}
