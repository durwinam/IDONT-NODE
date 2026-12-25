package rest

import (
	"bytes"
	"context"
	"crypto/subtle"
	"crypto/tls"
	"encoding/json"
	"errors"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	chimw "github.com/go-chi/chi/v5/middleware"
	"github.com/google/uuid"
	"github.com/pasarguard/node/config"
	"github.com/pasarguard/node/controller/mtproto"
)

func managementAPIKeyMiddleware(expected uuid.UUID) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			key, err := uuid.Parse(r.Header.Get("x-api-key"))
			if err != nil || subtle.ConstantTimeCompare([]byte(key.String()), []byte(expected.String())) != 1 {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("Pragma", "no-cache")
			w.Header().Set("X-Content-Type-Options", "nosniff")
			next.ServeHTTP(w, r)
		})
	}
}

func StartMTProtoManagementListener(tlsConfig *tls.Config, addr string, cfg *config.Config, manager *mtproto.Manager) (func(context.Context) error, error) {
	return StartMTProtoManagementListeners(tlsConfig, []string{addr}, cfg, manager)
}

func StartMTProtoManagementListeners(tlsConfig *tls.Config, addresses []string, cfg *config.Config, manager *mtproto.Manager) (func(context.Context) error, error) {
	if len(addresses) == 0 {
		return nil, errors.New("at least one MTProto management listen address is required")
	}
	router := chi.NewRouter()
	router.Use(chimw.Recoverer)
	router.Use(LogRequest)
	router.Use(managementAPIKeyMiddleware(cfg.ApiKey))
	s := &Service{MTProto: manager}
	router.Get("/", s.Health)
	router.Get("/health", s.Health)
	router.Post("/node/update", s.UpdateNode)
	router.Post("/node/core_update", s.UpdateCore)
	router.Post("/node/geofiles", s.UpdateGeoFiles)
	router.Post("/node/hard_reset", s.HardReset)
	router.Post("/outbounds/warp", s.CreateWarpOutbound)
	router.Post("/outbounds/nord", s.CreateNordOutbound)
	router.Post("/outbounds/psiphon", s.StartPsiphon)
	router.Delete("/outbounds/psiphon", s.StopPsiphon)
	router.Get("/mtproto/proxies", s.ListMTProto)
	router.Post("/mtproto/proxies", s.CreateMTProto)
	router.Put("/mtproto/proxies/{id}", s.UpdateMTProto)
	router.Post("/mtproto/secrets", s.GenerateMTProtoSecret)
	router.Post("/mtproto/proxies/{id}/test", s.TestMTProto)
	router.Put("/mtproto/proxies/{id}/enabled", s.SetMTProtoEnabled)
	router.Delete("/mtproto/proxies/{id}", s.DeleteMTProto)
	router.Get("/node/update/status", updateStatus)
	inbounds := mtproto.NewInboundManager(cfg.GeneratedConfigPath, cfg.MTGExecutablePath)
	registerInboundRoutes(router, inbounds)
	inbounds.SetTelemtBinary(cfg.TelemtExecutablePath)
	tunnels := mtproto.NewTunnelManager(cfg.GeneratedConfigPath, cfg.RatholeExecutablePath)
	registerTunnelRoutes(router, tunnels)

	server := &http.Server{
		TLSConfig:         tlsConfig,
		Handler:           router,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      90 * time.Second,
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
			return nil, err
		}
		listeners = append(listeners, listener)
	}
	if err := inbounds.Start(); err != nil {
		for _, opened := range listeners {
			_ = opened.Close()
		}
		return nil, err
	}
	go func() { // may download binaries: never delay Node startup
		if err := tunnels.Start(); err != nil {
			log.Printf("MTProto tunnels restore failed (tunnels stay stopped): %v", err)
		}
		if err := tunnels.Prefetch(); err != nil {
			log.Printf("rathole prefetch failed (will retry on first use): %v", err)
		}
		if err := inbounds.EnsureTelemt(); err != nil {
			log.Printf("telemt prefetch failed (will retry on first use): %v", err)
		}
	}()
	for _, listener := range listeners {
		listener := listener
		go func() {
			log.Printf("MTProto management API listening on %s", listener.Addr())
			if err := server.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
				log.Printf("MTProto management API error: %v", err)
			}
		}()
	}
	return func(ctx context.Context) error {
		inbounds.Close()
		tunnels.Close()
		return server.Shutdown(ctx)
	}, nil
}

// Health implements the root endpoint used by pasarguard-node-bridge.check_connectivity.
func (s *Service) Health(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]string{"status": "ok", "service": "idont-node-management-api"})
}

// maintenanceTimeout bounds a helper run: the helpers only schedule a systemd
// unit and return, so a helper that hangs is broken and must not pin a request.
const maintenanceTimeout = 60 * time.Second

// maintenanceMu admits one maintenance request at a time, so repeated calls
// cannot queue up restarts or updates (the helper unit names are per-second).
var maintenanceMu sync.Mutex

func runMaintenanceHelper(w http.ResponseWriter, helper string, payload []byte) {
	if !maintenanceMu.TryLock() {
		http.Error(w, "Another Node maintenance request is in progress", http.StatusConflict)
		return
	}
	defer maintenanceMu.Unlock()

	sudo, err := exec.LookPath("sudo")
	if err != nil {
		http.Error(w, "Node maintenance helper is unavailable: sudo was not found", http.StatusServiceUnavailable)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), maintenanceTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, sudo, "-n", helper)
	if len(payload) > 0 {
		cmd.Stdin = bytes.NewReader(payload)
	}
	output, err := cmd.CombinedOutput()
	if err != nil {
		// Helper output can contain local paths and operational details. Keep it in
		// the Node journal instead of returning it to remote API clients.
		log.Printf("Node maintenance helper %q failed: %v: %s", helper, err, strings.TrimSpace(string(output)))
		http.Error(w, "Could not schedule Node maintenance", http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusAccepted)
	_ = json.NewEncoder(w).Encode(map[string]string{"status": "accepted", "message": "Maintenance task scheduled"})
}

// UpdateNode schedules a rebuild from the installed, root-owned source snapshot.
func (s *Service) UpdateNode(w http.ResponseWriter, _ *http.Request) {
	name := os.Getenv("NODE_INSTANCE_NAME")
	helper := os.Getenv("NODE_UPDATE_HELPER")
	if !regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,29}$`).MatchString(name) || helper != "/usr/local/sbin/idont-node-update-"+name {
		http.Error(w, "Instance-scoped Node updater is not configured", http.StatusServiceUnavailable)
		return
	}
	runMaintenanceHelper(w, helper, nil)
}

// UpdateCore validates the bridge payload before passing it to the fixed root helper.
func (s *Service) UpdateCore(w http.ResponseWriter, r *http.Request) {
	var body map[string]any
	if !decodeJSON(w, r, &body) {
		return
	}
	version, _ := body["core_version"].(string)
	if version == "" {
		version, _ = body["version"].(string)
	}
	if version == "" {
		version = "latest"
	}
	if version != "latest" && !regexp.MustCompile(`^v?[0-9]+\.[0-9]+\.[0-9]+$`).MatchString(version) {
		http.Error(w, "core_version must be latest or a semantic X.Y.Z version", http.StatusBadRequest)
		return
	}
	name := os.Getenv("NODE_INSTANCE_NAME")
	if !regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,29}$`).MatchString(name) {
		http.Error(w, "Instance identity is not configured", http.StatusServiceUnavailable)
		return
	}
	payload, _ := json.Marshal(map[string]string{"core_version": version})
	runMaintenanceHelper(w, "/usr/local/sbin/idont-node-core-update-"+name, payload)
}

// UpdateGeoFiles is intentionally explicit until region-aware assets are implemented.
func (s *Service) UpdateGeoFiles(w http.ResponseWriter, _ *http.Request) {
	http.Error(w, "GeoIP/GeoSite region updates are not implemented in this Pro Node build", http.StatusNotImplemented)
}

// HardReset schedules a service restart outside the Node process cgroup.
func (s *Service) HardReset(w http.ResponseWriter, _ *http.Request) {
	name := os.Getenv("NODE_INSTANCE_NAME")
	if !regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,29}$`).MatchString(name) {
		http.Error(w, "Instance identity is not configured", http.StatusServiceUnavailable)
		return
	}
	runMaintenanceHelper(w, "/usr/local/sbin/idont-node-hard-reset-"+name, nil)
}
