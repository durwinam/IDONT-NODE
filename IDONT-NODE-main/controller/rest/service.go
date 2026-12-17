package rest

import (
	"context"
	"crypto/tls"
	"errors"
	"log"
	"net"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"

	"github.com/pasarguard/node/config"
	"github.com/pasarguard/node/controller"
	"github.com/pasarguard/node/controller/mtproto"
)

func New(cfg *config.Config) *Service {
	manager := mtproto.NewManager(cfg.GeneratedConfigPath, cfg.MTGExecutablePath)
	if err := manager.LoadAndRestore(); err != nil {
		log.Printf("[MTProto] failed to load persisted proxies: %v", err)
	}
	return NewWithMTProto(cfg, manager)
}

func NewWithMTProto(cfg *config.Config, manager *mtproto.Manager) *Service {
	s := &Service{
		Controller: *controller.New(cfg),
		MTProto:    manager,
	}
	s.setRouter()
	return s
}

func (s *Service) setRouter() {
	router := chi.NewRouter()

	// Api Handlers
	router.Use(middleware.Recoverer)
	router.Use(LogRequest)
	router.Use(s.validateApiKey)
	router.Use(s.trackRequest)

	router.Post("/start", s.Start)
	router.Get("/info", s.Base)
	router.Route("/mtproto", func(mt chi.Router) {
		mt.Get("/proxies", s.ListMTProto)
		mt.Post("/proxies", s.CreateMTProto)
		mt.Put("/proxies/{id}", s.UpdateMTProto)
		mt.Post("/secrets", s.GenerateMTProtoSecret)
		mt.Post("/proxies/{id}/test", s.TestMTProto)
		mt.Put("/proxies/{id}/enabled", s.SetMTProtoEnabled)
		mt.Delete("/proxies/{id}", s.DeleteMTProto)
	})

	router.Group(func(private chi.Router) {
		private.Use(s.checkBackendMiddleware)

		private.Put("/stop", s.Stop)
		private.Get("/logs", s.GetLogs)
		// stats api
		private.Route("/stats", func(statsGroup chi.Router) {
			statsGroup.Get("/", s.GetStats)
			statsGroup.Get("/latency", s.GetOutboundsLatency)
			statsGroup.Get("/user/online", s.GetUserOnlineStat)
			statsGroup.Get("/user/online_ip", s.GetUserOnlineIpListStats)
			statsGroup.Get("/backend", s.GetBackendStats)
			statsGroup.Get("/system", s.GetSystemStats)
		})
		private.Put("/user/sync", s.SyncUser)
		private.Put("/users/sync", s.SyncUsers)
		private.Put("/users/sync/chunked", s.SyncUsersChunked)

		// routing api (xray-only; non-xray backends get codes.Unimplemented -> 501).
		// Balancer info and test-route carry protobuf request bodies, so they use
		// POST: GET-with-body breaks fetch()-style clients and may be dropped by
		// intermediaries (RFC 9110 discourages it).
		private.Route("/routing", func(routingGroup chi.Router) {
			routingGroup.Get("/rules", s.ListRoutingRules)
			routingGroup.Put("/rules", s.AddRoutingRule)
			routingGroup.Delete("/rules", s.RemoveRoutingRule)
			routingGroup.Post("/balancer", s.GetBalancerInfo)
			routingGroup.Put("/balancer/override", s.OverrideBalancerTarget)
			routingGroup.Post("/test", s.TestRoute)
		})
	})

	s.Router = router
}

type Service struct {
	controller.Controller
	Router  chi.Router
	MTProto *mtproto.Manager
}

func StartHttpListener(tlsConfig *tls.Config, addr string, cfg *config.Config) (func(ctx context.Context) error, controller.Service, error) {
	manager := mtproto.NewManager(cfg.GeneratedConfigPath, cfg.MTGExecutablePath)
	if err := manager.LoadAndRestore(); err != nil {
		log.Printf("[MTProto] failed to load persisted proxies: %v", err)
	}
	return StartHttpListenerWithMTProto(tlsConfig, addr, cfg, manager)
}

func StartHttpListenerWithMTProto(tlsConfig *tls.Config, addr string, cfg *config.Config, manager *mtproto.Manager) (func(ctx context.Context) error, controller.Service, error) {
	return StartHttpListenersWithMTProto(tlsConfig, []string{addr}, cfg, manager)
}

func StartHttpListenersWithMTProto(tlsConfig *tls.Config, addresses []string, cfg *config.Config, manager *mtproto.Manager) (func(ctx context.Context) error, controller.Service, error) {
	if len(addresses) == 0 {
		return nil, nil, errors.New("at least one HTTP listen address is required")
	}
	s := NewWithMTProto(cfg, manager)

	httpServer := &http.Server{
		TLSConfig:         tlsConfig,
		Handler:           s.Router,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       30 * time.Second,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    32 << 10,
	}

	listeners := make([]net.Listener, 0, len(addresses))
	for _, addr := range addresses {
		listener, err := tls.Listen("tcp", addr, tlsConfig)
		if err != nil {
			for _, opened := range listeners {
				_ = opened.Close()
			}
			return nil, nil, err
		}
		listeners = append(listeners, listener)
	}
	for _, listener := range listeners {
		listener := listener
		go func() {
			log.Println("HTTP Server listening on", listener.Addr())
			if err := httpServer.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
				log.Printf("HTTP server error: %v", err)
			}
		}()
	}

	// Return a shutdown function for HTTP server
	return httpServer.Shutdown, s, nil
}
