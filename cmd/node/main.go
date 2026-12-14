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

	serviceAddresses := make([]string, 0, len(cfg.NodeHosts))
	managementAddresses := make([]string, 0, len(cfg.NodeHosts))
	for _, host := range cfg.NodeHosts {
		serviceAddresses = append(serviceAddresses, net.JoinHostPort(host, strconv.Itoa(cfg.ServicePort)))
		managementAddresses = append(managementAddresses, net.JoinHostPort(host, strconv.Itoa(cfg.APIPort)))
	}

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
	managementShutdown, err := rest.StartMTProtoManagementListeners(tlsConfig, managementAddresses, cfg, mtprotoManager)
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
		shutdownFunc, service, err = rest.StartHttpListenersWithMTProto(tlsConfig, serviceAddresses, cfg, mtprotoManager)
	} else {
		shutdownFunc, service, err = rpc.StartGRPCListeners(tlsConfig, serviceAddresses, cfg)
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
