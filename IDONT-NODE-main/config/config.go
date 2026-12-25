package config

import (
	"errors"
	"fmt"
	"log"
	"net/netip"
	"os"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/joho/godotenv"
)

type Config struct {
	ServicePort                 int
	APIPort                     int
	NodeHost                    string // Deprecated compatibility field: first configured listener address.
	NodeHosts                   []string
	XrayExecutablePath          string
	XrayAssetsPath              string
	SslCertFile                 string
	SslKeyFile                  string
	ApiKey                      uuid.UUID
	ServiceProtocol             string
	Debug                       bool
	GeneratedConfigPath         string
	MTGExecutablePath           string
	RatholeExecutablePath       string
	TelemtExecutablePath        string
	LogBufferSize               int
	StartupLogTailSize          int
	StatsUpdateIntervalSeconds  int
	StatsCleanupIntervalSeconds int
	// KeepAliveGraceSeconds is how long past the panel keep-alive the node waits before it
	// stops the core. A longer grace keeps configs up through panel restarts and network blips.
	KeepAliveGraceSeconds int

	// WireGuard host routing (Linux). See .env.example for semantics.
	WGHostRouting        bool
	WGNATOutputInterface string
	WGNATEgressOnly      bool
	WGNATDisable         bool
	WGRouteTable         string
	WGRouteOutInterface  string
}

func Load() (*Config, error) {
	err := godotenv.Load()
	if err != nil {
		log.Printf("[Warning] Failed to load env file, if you're using 'Docker' and you set 'environment' or 'env_file' variable, don't worry, everything is fine. Error: %v", err)
	}

	cfg := &Config{
		ServicePort:                 GetEnvAsInt("SERVICE_PORT", 62050),
		APIPort:                     GetEnvAsInt("API_PORT", 62051),
		XrayExecutablePath:          GetEnv("XRAY_EXECUTABLE_PATH", "/usr/local/bin/xray"),
		XrayAssetsPath:              GetEnv("XRAY_ASSETS_PATH", "/usr/local/share/xray"),
		SslCertFile:                 GetEnv("SSL_CERT_FILE", "/var/lib/itp-node/certs/ssl_cert.pem"),
		SslKeyFile:                  GetEnv("SSL_KEY_FILE", "/var/lib/itp-node/certs/ssl_key.pem"),
		GeneratedConfigPath:         GetEnv("GENERATED_CONFIG_PATH", "/var/lib/itp-node/generated/"),
		MTGExecutablePath:           GetEnv("MTG_EXECUTABLE_PATH", "/usr/local/bin/mtg"),
		RatholeExecutablePath:       GetEnv("RATHOLE_EXECUTABLE_PATH", "/usr/local/bin/rathole"),
		TelemtExecutablePath:        GetEnv("TELEMT_EXECUTABLE_PATH", "/usr/local/bin/telemt"),
		ServiceProtocol:             GetEnv("SERVICE_PROTOCOL", "grpc"),
		Debug:                       GetEnvAsBool("DEBUG", false),
		LogBufferSize:               GetEnvAsInt("LOG_BUFFER_SIZE", 10000),
		StartupLogTailSize:          GetEnvAsInt("STARTUP_LOG_TAIL_SIZE", 200),
		StatsUpdateIntervalSeconds:  GetEnvAsInt("STATS_UPDATE_INTERVAL_SECONDS", 10),
		StatsCleanupIntervalSeconds: GetEnvAsInt("STATS_CLEANUP_INTERVAL_SECONDS", 300),
		KeepAliveGraceSeconds:       GetEnvAsInt("KEEP_ALIVE_GRACE_SECONDS", 300),

		WGHostRouting:        GetEnvAsBool("PG_NODE_WG_HOST_ROUTING", true),
		WGNATOutputInterface: GetEnv("PG_NODE_WG_NAT_OUTPUT_INTERFACE", ""),
		WGNATEgressOnly:      GetEnvAsBool("PG_NODE_WG_NAT_EGRESS_ONLY", true),
		WGNATDisable:         GetEnvAsBool("PG_NODE_WG_NAT_DISABLE", false),
		WGRouteTable:         GetEnv("PG_NODE_WG_ROUTE_TABLE", ""),
		WGRouteOutInterface:  GetEnv("PG_NODE_WG_ROUTE_OUT_INTERFACE", ""),
	}

	// time.NewTicker panics on a non-positive duration, so reject bad intervals up front.
	if cfg.StatsUpdateIntervalSeconds <= 0 {
		log.Printf("[Warning] STATS_UPDATE_INTERVAL_SECONDS must be greater than 0, got %d. Falling back to 10.", cfg.StatsUpdateIntervalSeconds)
		cfg.StatsUpdateIntervalSeconds = 10
	}
	if cfg.StatsCleanupIntervalSeconds <= 0 {
		log.Printf("[Warning] STATS_CLEANUP_INTERVAL_SECONDS must be greater than 0, got %d. Falling back to 300.", cfg.StatsCleanupIntervalSeconds)
		cfg.StatsCleanupIntervalSeconds = 300
	}
	if cfg.KeepAliveGraceSeconds <= 0 {
		log.Printf("[Warning] KEEP_ALIVE_GRACE_SECONDS must be greater than 0, got %d. Falling back to 300.", cfg.KeepAliveGraceSeconds)
		cfg.KeepAliveGraceSeconds = 300
	}
	if cfg.LogBufferSize <= 0 {
		log.Printf("[Warning] LOG_BUFFER_SIZE must be greater than 0, got %d. Falling back to 1.", cfg.LogBufferSize)
		cfg.LogBufferSize = 1
	}

	// The API key is the node's only authentication. A missing, malformed or all-zero key
	// would leave the node accepting the all-zero UUID, so Load reports it as an error
	// (main exits). cfg is still returned complete for NewTestConfig, which sets its own key.
	var apiKeyErr error
	if GetEnv("API_KEY", "") == "" {
		apiKeyErr = errors.New("API_KEY is not set")
	} else {
		cfg.ApiKey, apiKeyErr = GetEnvAsUUID("API_KEY")
	}
	if apiKeyErr == nil && cfg.ApiKey == uuid.Nil {
		apiKeyErr = errors.New("must not be the all-zero UUID")
	}
	if apiKeyErr != nil {
		apiKeyErr = fmt.Errorf("invalid API_KEY: %w", apiKeyErr)
	}

	var nodeHostErr error
	listenAddresses := strings.TrimSpace(GetEnv("NODE_LISTEN_ADDRESSES", ""))
	if listenAddresses == "" {
		// Backward compatibility for existing installations.
		listenAddresses = GetEnv("NODE_HOST", "0.0.0.0")
	}
	cfg.NodeHosts, nodeHostErr = parseNodeHosts(listenAddresses)
	if nodeHostErr != nil {
		return cfg, fmt.Errorf("invalid NODE_LISTEN_ADDRESSES/NODE_HOST: %w", nodeHostErr)
	}
	cfg.NodeHost = cfg.NodeHosts[0]
	if cfg.APIPort < 1 || cfg.APIPort > 65535 {
		return cfg, fmt.Errorf("API_PORT must be between 1 and 65535")
	}
	if cfg.ServicePort < 1 || cfg.ServicePort > 65535 {
		return cfg, fmt.Errorf("SERVICE_PORT must be between 1 and 65535")
	}
	if cfg.APIPort == cfg.ServicePort {
		return cfg, fmt.Errorf("API_PORT and SERVICE_PORT must be different")
	}

	return cfg, apiKeyErr
}

// parseNodeHosts validates one or more comma-separated local listener IPs.
// Wildcard addresses cannot be combined with specific addresses.
func parseNodeHosts(value string) ([]string, error) {
	parts := strings.Split(value, ",")
	seen := make(map[string]struct{}, len(parts))
	hosts := make([]string, 0, len(parts))
	wildcard := false
	for _, part := range parts {
		host := strings.TrimSpace(part)
		if strings.EqualFold(host, "localhost") {
			host = "127.0.0.1"
		}
		if host == "" {
			return nil, fmt.Errorf("empty listener address")
		}
		addr, err := netip.ParseAddr(host)
		if err != nil {
			return nil, fmt.Errorf("%q is not an IP address (DNS names are not valid bind addresses)", host)
		}
		host = addr.String()
		if _, ok := seen[host]; ok {
			continue
		}
		seen[host] = struct{}{}
		if addr.IsUnspecified() {
			wildcard = true
		}
		hosts = append(hosts, host)
	}
	if len(hosts) == 0 {
		return nil, fmt.Errorf("at least one listener address is required")
	}
	if wildcard && len(hosts) > 1 {
		return nil, fmt.Errorf("wildcard addresses 0.0.0.0 or :: cannot be combined with specific addresses")
	}
	return hosts, nil
}

// NewTestConfig creates a config for testing
func NewTestConfig(generatedConfigPath string, key uuid.UUID) *Config {
	cfg, _ := Load()
	cfg.GeneratedConfigPath = generatedConfigPath
	cfg.ApiKey = key
	return cfg
}

func GetEnv(key, fallback string) string {
	value, exists := os.LookupEnv(key)
	if !exists {
		value = fallback
	}
	return value
}

func GetEnvAsBool(name string, defaultVal bool) bool {
	valStr := GetEnv(name, "")
	if val, err := strconv.ParseBool(valStr); err == nil {
		return val
	}
	return defaultVal
}

func GetEnvAsInt(name string, defaultVal int) int {
	valStr := GetEnv(name, "")
	if val, err := strconv.Atoi(valStr); err == nil {
		return val
	}
	return defaultVal
}

func GetEnvAsUUID(name string) (uuid.UUID, error) {
	valStr := GetEnv(name, "")

	val, err := uuid.Parse(valStr)
	if err != nil {
		return uuid.Nil, err
	}
	return val, nil
}
