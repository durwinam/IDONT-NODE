package rpc

import (
	"context"
	"crypto/tls"
	"fmt"
	"log"
	"net"

	"github.com/pasarguard/node/common"
	"github.com/pasarguard/node/config"
	"github.com/pasarguard/node/controller"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
)

type Service struct {
	common.UnimplementedNodeServiceServer
	controller.Controller
}

func New(cfg *config.Config) *Service {
	return &Service{
		Controller: *controller.New(cfg),
	}
}

func StartGRPCListener(tlsConfig *tls.Config, addr string, cfg *config.Config) (func(ctx context.Context) error, controller.Service, error) {
	return StartGRPCListeners(tlsConfig, []string{addr}, cfg)
}

func StartGRPCListeners(tlsConfig *tls.Config, addresses []string, cfg *config.Config) (func(ctx context.Context) error, controller.Service, error) {
	if len(addresses) == 0 {
		return nil, nil, fmt.Errorf("at least one gRPC listen address is required")
	}
	s := New(cfg)

	creds := credentials.NewTLS(tlsConfig)

	// Create the gRPC server with conditional middleware
	// Set max message size to 64MB to handle large configs and user data
	const maxMsgSize = 64 * 1024 * 1024 // 64MB
	grpcServer := grpc.NewServer(
		grpc.Creds(creds),
		grpc.MaxRecvMsgSize(maxMsgSize),
		grpc.MaxSendMsgSize(maxMsgSize),
		grpc.UnaryInterceptor(ConditionalMiddleware(s)),
		grpc.StreamInterceptor(ConditionalStreamMiddleware(s)),
	)

	// Register the service
	common.RegisterNodeServiceServer(grpcServer, s)

	listeners := make([]net.Listener, 0, len(addresses))
	for _, addr := range addresses {
		listener, err := net.Listen("tcp", addr)
		if err != nil {
			for _, opened := range listeners {
				_ = opened.Close()
			}
			return nil, nil, fmt.Errorf("failed to listen on %s: %w", addr, err)
		}
		listeners = append(listeners, listener)
	}
	for _, listener := range listeners {
		listener := listener
		go func() {
			log.Println("gRPC Server listening on", listener.Addr())
			if err := grpcServer.Serve(listener); err != nil {
				log.Printf("gRPC server error: %v", err)
			}
		}()
	}

	// Create a shutdown function for gRPC server
	return func(ctx context.Context) error {
		// Graceful stop for gRPC server
		stopped := make(chan struct{})
		go func() {
			grpcServer.GracefulStop()
			close(stopped)
		}()

		// Wait for server to stop or context to timeout
		select {
		case <-stopped:
			return nil
		case <-ctx.Done():
			grpcServer.Stop() // Force stop if graceful stop times out
			return ctx.Err()
		}
	}, s, nil
}
