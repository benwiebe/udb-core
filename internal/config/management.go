package config

import (
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
)

// ManagementOrigin is a normalized browser origin allowed by configuration.
type ManagementOrigin struct{ Scheme, Authority, Origin string }

func ParseManagementOrigin(raw string) (ManagementOrigin, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Opaque != "" || u.User != nil || u.Host == "" || u.Path != "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return ManagementOrigin{}, fmt.Errorf("management origin must contain only a scheme and authority")
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return ManagementOrigin{}, fmt.Errorf("management origin scheme must be http or https")
	}
	if strings.HasSuffix(u.Host, ":") {
		return ManagementOrigin{}, fmt.Errorf("management origin has an invalid port")
	}
	host := strings.ToLower(u.Hostname())
	port := u.Port()
	if host == "" || strings.ContainsAny(host, "%* /\\\t\r\n") {
		return ManagementOrigin{}, fmt.Errorf("management origin has an invalid hostname")
	}
	if strings.Contains(host, ":") {
		if _, err := netip.ParseAddr(host); err != nil {
			return ManagementOrigin{}, fmt.Errorf("management origin has an invalid IP address")
		}
	}
	if port != "" {
		n, e := strconv.ParseUint(port, 10, 16)
		if e != nil || n == 0 {
			return ManagementOrigin{}, fmt.Errorf("management origin has an invalid port")
		}
		port = strconv.FormatUint(n, 10)
	}
	if (scheme == "http" && port == "80") || (scheme == "https" && port == "443") {
		port = ""
	}
	authority := host
	if strings.Contains(host, ":") {
		authority = "[" + host + "]"
	}
	if port != "" {
		authority = net.JoinHostPort(host, port)
	}
	return ManagementOrigin{Scheme: scheme, Authority: authority, Origin: scheme + "://" + authority}, nil
}

// ListenAddress returns the configured IP listener or the default wildcard port.
func (c ManagementConfig) ListenAddress() (string, error) {
	if c.Listen == "" {
		return ":8081", nil
	}
	host, port, err := net.SplitHostPort(c.Listen)
	number, portErr := strconv.ParseUint(port, 10, 16)
	if err == nil && portErr == nil && number != 0 {
		if host == "" {
			return c.Listen, nil
		}
		if ip, err := netip.ParseAddr(host); err == nil && (ip.IsUnspecified() || ip.IsLoopback() || ip.IsGlobalUnicast()) {
			return c.Listen, nil
		}
	}
	return "", fmt.Errorf("management.listen must be :port or IP:port")
}

func (c ManagementConfig) Validate() error {
	if _, err := c.ListenAddress(); err != nil {
		return err
	}
	for _, origin := range c.AllowedOrigins {
		if _, err := ParseManagementOrigin(origin); err != nil {
			return err
		}
	}
	if c.BasicAuth != nil && (c.BasicAuth.Username == "" || c.BasicAuth.Password == "" || strings.Contains(c.BasicAuth.Username, ":")) {
		return fmt.Errorf("management.basicAuth requires a nonempty username without a colon and a nonempty password")
	}
	return nil
}
