package tunnel

import (
	"context"
	"errors"
	"net"
	"sort"
	"strings"
	"sync"
	"time"
)

// A quick tunnel gets a brand-new name under trycloudflare.com, and Cloudflare
// publishes it in DNS a few seconds after cloudflared registers (anywhere from
// 0 to 15 s). Asking the system resolver for the name before that makes it
// cache "no such host" — systemd-resolved for a minute, the home router often
// longer — and a phone on the same Wi-Fi then cannot open the WebApp either.
//
// So the daemon never asks the system resolver about a fresh tunnel name: it
// asks Cloudflare's authoritative servers directly (nobody caches those
// answers), waits until they publish it, and health-checks by dialling the
// address they give. Where port 53 is blocked it falls back to waiting.

const quickZone = "trycloudflare.com"

var (
	// errNotPublished: the authoritative servers do not know the name yet.
	errNotPublished = errors.New("the tunnel name is not published in DNS yet")
	// errNoAuthDNS: Cloudflare's DNS servers cannot be asked from here.
	errNoAuthDNS = errors.New("cannot reach Cloudflare's DNS servers directly")
)

type authResolver struct {
	mu      sync.Mutex
	servers []string // ip:53, IPv4 first
	fetched time.Time
}

var authDNS = &authResolver{}

// quickLookup resolves a trycloudflare.com name at the source; tests swap it.
var quickLookup = authDNS.lookup

func isQuickHost(host string) bool {
	return strings.HasSuffix(strings.TrimSuffix(host, "."), "."+quickZone)
}

// nameservers returns the zone's authoritative servers. Looking up the zone's
// NS records through the system resolver is safe: they always exist.
func (a *authResolver) nameservers(ctx context.Context) ([]string, error) {
	a.mu.Lock()
	if len(a.servers) > 0 && time.Since(a.fetched) < 6*time.Hour {
		s := a.servers
		a.mu.Unlock()
		return s, nil
	}
	a.mu.Unlock()

	nss, err := net.DefaultResolver.LookupNS(ctx, quickZone)
	if err != nil {
		return nil, err
	}
	var v4, v6 []string
	for i, ns := range nss {
		if i == 3 {
			break
		}
		ips, err := net.DefaultResolver.LookupIPAddr(ctx, strings.TrimSuffix(ns.Host, "."))
		if err != nil {
			continue
		}
		for _, ip := range ips {
			addr := net.JoinHostPort(ip.IP.String(), "53")
			if ip.IP.To4() != nil {
				v4 = append(v4, addr)
			} else {
				v6 = append(v6, addr)
			}
		}
	}
	// Many homes have no IPv6 route, so IPv4 goes first.
	servers := append(v4, v6...)
	if len(servers) == 0 {
		return nil, errors.New("no address for the trycloudflare.com name servers")
	}
	a.mu.Lock()
	a.servers, a.fetched = servers, time.Now()
	a.mu.Unlock()
	return servers, nil
}

// lookup asks the authoritative servers for host's addresses. It returns
// errNotPublished when they answer that the name does not exist.
func (a *authResolver) lookup(ctx context.Context, host string) ([]string, error) {
	servers, err := a.nameservers(ctx)
	if err != nil {
		return nil, errors.Join(errNoAuthDNS, err)
	}
	var lastErr error
	for i, server := range servers {
		if i == 3 {
			break
		}
		r := &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, network, server)
		}}
		c, cancel := context.WithTimeout(ctx, 3*time.Second)
		addrs, err := r.LookupHost(c, host)
		cancel()
		if err == nil && len(addrs) > 0 {
			return preferIPv4(addrs), nil
		}
		var dnsErr *net.DNSError
		if errors.As(err, &dnsErr) && dnsErr.IsNotFound {
			// An authoritative "no": asking the others will not help.
			return nil, errNotPublished
		}
		lastErr = err
	}
	return nil, errors.Join(errNoAuthDNS, lastErr)
}

func preferIPv4(addrs []string) []string {
	out := append([]string(nil), addrs...)
	sort.SliceStable(out, func(i, j int) bool {
		return net.ParseIP(out[i]).To4() != nil && net.ParseIP(out[j]).To4() == nil
	})
	return out
}

// waitPublished polls the authoritative servers until they publish host.
// It returns errNoAuthDNS soon when they cannot be asked, and errNotPublished
// when the name is still missing after within.
func waitPublished(ctx context.Context, host string, within time.Duration) error {
	deadline := time.Now().Add(within)
	unreachable := 0
	for {
		_, err := quickLookup(ctx, host)
		switch {
		case err == nil:
			return nil
		case errors.Is(err, errNotPublished):
			unreachable = 0
		default:
			unreachable++
			if unreachable >= 3 {
				return err
			}
		}
		if time.Now().After(deadline) {
			return errNotPublished
		}
		if !sleepCtx(ctx, time.Second) {
			return ctx.Err()
		}
	}
}

// dialQuick connects to a trycloudflare.com name through the address its
// authoritative servers give, so the health check neither depends on nor
// poisons the local DNS cache. Other names dial normally, and so do quick
// names when Cloudflare's DNS cannot be asked from here.
func dialQuick(ctx context.Context, network, addr string) (net.Conn, error) {
	var d net.Dialer
	host, port, err := net.SplitHostPort(addr)
	if err != nil || !isQuickHost(host) {
		return d.DialContext(ctx, network, addr)
	}
	ips, err := quickLookup(ctx, host)
	if errors.Is(err, errNotPublished) {
		return nil, err
	}
	if err != nil {
		return d.DialContext(ctx, network, addr)
	}
	var lastErr error
	for _, ip := range ips {
		c, err := d.DialContext(ctx, network, net.JoinHostPort(ip, port))
		if err == nil {
			return c, nil
		}
		lastErr = err
	}
	return nil, lastErr
}
