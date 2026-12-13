package main

import (
	"context"
	"log"
	"net"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"github.com/pasarguard/node/config"
	"github.com/pasarguard/node/controller"
	"github.com/pasarguard/node/controller/mtproto"
	"github.com/pasarguard/node/controller/rest"
	"github.com/pasarguard/node/controller/rpc"
	"github.com/pasarguard/node/pkg/tlsutil"
)

func main() {
	cfg, err := config.Load()
	if err != nil {
		log.Fatal(err)
	}

	addr := net.JoinHostPort(cfg.NodeHost, strconv.Itoa(cfg.ServicePort))

	tlsConfig, err := tlsutil.LoadTLSCredentials(cfg.SslCertFile, cfg.SslKeyFile)
	if err != nil {
		log.Fatal(err)
	}

	log.Printf("Starting Node: v%s", controller.NodeVersion)

	var shutdownFunc func(ctx context.Context) error
	var service controller.Service
	mtprotoManager := mtproto.NewManager(cfg.GeneratedConfigPath, cfg.MTGExecutablePath)
	if err := mtprotoManager.LoadAndRestore(); err != nil {
		log.Fatalf("Failed to restore MTProto proxies: %v", err)
	}
	managementAddr := net.JoinHostPort(cfg.NodeHost, strconv.Itoa(cfg.APIPort))
	managementShutdown, err := rest.StartMTProtoManagementListener(tlsConfig, managementAddr, cfg, mtprotoManager)
	if err != nil {
		log.Fatal(err)
	}
	defer mtprotoManager.Close()
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := managementShutdown(ctx); err != nil {
			log.Printf("MTProto management API shutdown error: %v", err)
		}
	}()

	if cfg.ServiceProtocol == "rest" {
		shutdownFunc, service, err = rest.StartHttpListenerWithMTProto(tlsConfig, addr, cfg, mtprotoManager)
	} else {
		shutdownFunc, service, err = rpc.StartGRPCListener(tlsConfig, addr, cfg)
	}
	if err != nil {
		log.Fatal(err)
	}

	defer service.Disconnect()

	stopChan := make(chan os.Signal, 1)
	signal.Notify(stopChan, os.Interrupt, syscall.SIGTERM)

	<-stopChan
	log.Println("Shutting down server...")

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	if err = shutdownFunc(ctx); err != nil {
		log.Printf("Server shutdown error: %v", err)
	}

	log.Println("Server gracefully stopped")
}
