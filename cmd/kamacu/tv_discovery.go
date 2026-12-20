package main

import (
	"errors"
	"net"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/libp2p/zeroconf/v2"
)

const tvService = "_kamacu._tcp"

// The HTTPS proxy is the address the TV needs. The actual HTTP listener is
// usually loopback-only and must stay that way even during discovery.
type tvAddress struct {
	host string
	port int
}

func (c *serveCmd) discoveryTarget() (*tvAddress, error) {
	value := c.tvDiscovery
	switch value {
	case "", "false":
		return nil, nil
	case "true":
		if len(c.allowedHosts) != 1 {
			return nil, errors.New("use a single --allowed-host or select one with --tv-discovery=https://host:port")
		}
		value = "https://" + c.allowedHosts[0]
	}
	u, err := url.Parse(value)
	if err != nil || u.Scheme != "https" || u.User != nil || strings.HasSuffix(u.Host, ":") ||
		(u.EscapedPath() != "" && u.EscapedPath() != "/") || strings.ContainsAny(value, "?#[]") {
		return nil, errors.New("use an HTTPS origin without credentials, path, query or fragment")
	}
	host, err := validateAllowedHost(u.Hostname())
	// Each DNS-SD TXT string, including the key and '=', fits in 255 bytes.
	if err != nil || len("host="+host) > 255 || !slices.Contains(c.allowedHosts, host) {
		return nil, errors.New("select an --allowed-host of up to 250 characters")
	}
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return nil, errors.New("the TV needs a reachable HTTPS proxy")
	}
	// Match Server.fromDiscovery. WebView interprets short, octal and hex
	// numeric hosts as IPv4 addresses. Only advertise canonical IPv4.
	if last := host[strings.LastIndexByte(host, '.')+1:]; last[0] < 'a' || last[0] > 'z' {
		ip := net.ParseIP(host).To4()
		if ip == nil || ip[0] == 0 || ip[0] == 127 || ip[0] >= 224 {
			return nil, errors.New("use a DNS hostname or a unicast IPv4 address reachable from the TV")
		}
	}
	port := 443
	if u.Port() != "" {
		port, err = strconv.Atoi(u.Port())
		if err != nil || port < 1 || port > 65535 {
			return nil, errors.New("invalid HTTPS port")
		}
	}
	return &tvAddress{host, port}, nil
}

func (a tvAddress) announce() (*zeroconf.Server, error) {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil, err
	}
	var lan []net.Interface
	for _, iface := range ifaces {
		const required = net.FlagUp | net.FlagMulticast
		if iface.Flags&required != required || iface.Flags&(net.FlagLoopback|net.FlagPointToPoint) != 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, addr := range addrs {
			if network, ok := addr.(*net.IPNet); ok && network.IP.IsPrivate() {
				lan = append(lan, iface)
				break
			}
		}
	}
	if len(lan) == 0 {
		return nil, errors.New("no multicast interface with a private LAN address")
	}
	// Avoid disclosing the machine name. With no fixed addresses zeroconf
	// answers with the local addresses of the receiving interface. The app
	// only uses the host in TXT and the HTTPS port in SRV.
	name := "kamacu-" + uuid.NewString()[:8]
	return zeroconf.RegisterProxy(name, tvService, "local.", a.port, name, nil,
		[]string{"txtvers=1", "host=" + a.host}, lan, zeroconf.TTL(30))
}
