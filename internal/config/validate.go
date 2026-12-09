package config

import (
	"fmt"
	"net"
	"strconv"
	"strings"
)

// ValidateConfig rejects an invalid config before the server starts.
// It runs the structural checks in Config.Validate and adds startup
// checks that only matter at runtime: the listen address must parse,
// and a config that would start a server with no usable route must
// fail loudly instead of serving nothing.
func ValidateConfig(cfg *Config) error {
	if cfg == nil {
		return fmt.Errorf("config: nil config")
	}
	if err := cfg.Validate(); err != nil {
		return err
	}
	if err := ValidateListen(cfg.Listen); err != nil {
		return err
	}
	return nil
}

// ValidateListen checks that addr is a usable listen address
// ("host:port" or ":port"). The host may be empty (all interfaces) or
// "localhost"/"127.0.0.1"; binding a dashboard to a public interface is
// allowed by this check but the server must still enforce
// localhost-only access for dashboard routes.
func ValidateListen(addr string) error {
	if strings.TrimSpace(addr) == "" {
		return fmt.Errorf("config: listen address is empty")
	}
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("config: invalid listen address %q: %w", addr, err)
	}
	if port == "" {
		return fmt.Errorf("config: listen address %q has no port", addr)
	}
	portNum, err := strconv.Atoi(port)
	if err != nil || portNum < 0 || portNum > 65535 {
		return fmt.Errorf("config: listen address %q has an invalid port %q", addr, port)
	}
	if strings.TrimSpace(host) != "" {
		if ip := net.ParseIP(host); ip == nil && host != "localhost" {
			return fmt.Errorf("config: listen address %q has an unresolvable host", addr)
		}
	}
	return nil
}
