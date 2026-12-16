package api

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"strings"
	"syscall"
	"time"

	"github.com/jpnorenam/rag-snap/cmd/cli/basic/processing"
)

// egressTimeout bounds each guarded request, like the CLI's crawl client.
const egressTimeout = 2 * time.Minute

// blockedNets are the ranges a remote principal may not make the daemon reach,
// on top of what net.IP's predicates cover (loopback, RFC 1918 and fc00::/7,
// link-local, multicast, unspecified).
var blockedNets = mustCIDRs(
	"0.0.0.0/8",     // "this network"; 0.x addresses reach the local host on Linux
	"100.64.0.0/10", // RFC 6598 shared address space (CGNAT)
)

func mustCIDRs(cidrs ...string) []*net.IPNet {
	out := make([]*net.IPNet, 0, len(cidrs))
	for _, c := range cidrs {
		_, n, err := net.ParseCIDR(c)
		if err != nil {
			panic(err)
		}
		out = append(out, n)
	}
	return out
}

// egressGuard decides which destinations fetches by remote principals may
// reach. The check runs at dial time, after DNS resolution, so it applies to
// every redirect hop and every DNS answer (no rebinding window).
type egressGuard struct {
	allowNets  []*net.IPNet
	allowHosts map[string]bool
}

// newEgressGuard parses api.remote.egress.allow: each entry is a CIDR, an IP or
// a hostname.
func newEgressGuard(allow []string) *egressGuard {
	g := &egressGuard{allowHosts: map[string]bool{}}
	for _, entry := range allow {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		if _, n, err := net.ParseCIDR(entry); err == nil {
			g.allowNets = append(g.allowNets, n)
			continue
		}
		if ip := net.ParseIP(entry); ip != nil {
			bits := 128
			if ip.To4() != nil {
				ip, bits = ip.To4(), 32
			}
			g.allowNets = append(g.allowNets, &net.IPNet{IP: ip, Mask: net.CIDRMask(bits, bits)})
			continue
		}
		g.allowHosts[strings.ToLower(strings.TrimSuffix(entry, "."))] = true
	}
	return g
}

// blocked reports whether ip is in a restricted range.
func blocked(ip net.IP) bool {
	if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() ||
		ip.IsInterfaceLocalMulticast() || ip.IsMulticast() || ip.IsUnspecified() {
		return true
	}
	for _, n := range blockedNets {
		if n.Contains(ip) {
			return true
		}
	}
	return false
}

// checkIP returns an error naming the address and the allowlist key when ip is
// restricted and not allowlisted.
func (g *egressGuard) checkIP(ip net.IP) error {
	if !blocked(ip) {
		return nil
	}
	for _, n := range g.allowNets {
		if n.Contains(ip) {
			return nil
		}
	}
	return fmt.Errorf("connection to %s refused: remote callers may not reach loopback, private, "+
		"link-local or similar addresses; an administrator can allow it in %s", ip, confAPIRemoteEgressAllow)
}

// control is the net.Dialer Control hook: address is the resolved "ip:port".
func (g *egressGuard) control(_, address string, _ syscall.RawConn) error {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return err
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return fmt.Errorf("connection to %s refused: unresolved address", address)
	}
	return g.checkIP(ip)
}

// client returns an HTTP client whose every connection goes through the guard.
// An allowlisted hostname is dialed without the IP check. Proxies from the
// environment are not used: a proxy would hide the real destination.
func (g *egressGuard) client() *http.Client {
	guarded := &net.Dialer{Timeout: 30 * time.Second, Control: g.control}
	plain := &net.Dialer{Timeout: 30 * time.Second}
	transport := &http.Transport{
		Proxy: nil,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			host, _, err := net.SplitHostPort(addr)
			if err == nil && g.allowHosts[strings.ToLower(strings.TrimSuffix(host, "."))] {
				return plain.DialContext(ctx, network, addr)
			}
			return guarded.DialContext(ctx, network, addr)
		},
		ForceAttemptHTTP2:   true,
		TLSHandshakeTimeout: 10 * time.Second,
		IdleConnTimeout:     90 * time.Second,
	}
	return &http.Client{Transport: transport, Timeout: egressTimeout}
}

// egressContext returns ctx carrying the guarded HTTP client when p is an OIDC
// principal, so the source fetchers apply the guard; local principals keep the
// unrestricted default clients.
func (s *Server) egressContext(ctx context.Context, p Principal) context.Context {
	if p.Kind != PrincipalOIDC {
		return ctx
	}
	s.egressOnce.Do(func() {
		s.egressClient = newEgressGuard(s.remote.EgressAllow).client()
	})
	return processing.WithHTTPClient(ctx, s.egressClient)
}
