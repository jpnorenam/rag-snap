package api

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jpnorenam/rag-snap/cmd/cli/basic/processing"
)

func TestBlockedRanges(t *testing.T) {
	for addr, want := range map[string]bool{
		"127.0.0.1": true, "::1": true, "10.0.0.5": true, "172.16.0.1": true, "192.168.1.1": true,
		"100.64.0.1": true, "169.254.169.254": true, "fe80::1": true, "fd00::1": true,
		"0.0.0.0": true, "0.1.2.3": true, "::": true, "224.0.0.1": true, "ff02::1": true,
		"::ffff:10.0.0.5": true,
		"8.8.8.8":         false, "1.1.1.1": false, "2606:4700:4700::1111": false, "100.128.0.1": false,
	} {
		if got := blocked(net.ParseIP(addr)); got != want {
			t.Errorf("blocked(%s) = %v, want %v", addr, got, want)
		}
	}
}

// fetch GETs url with client, closing any body, and returns the error.
func fetch(client *http.Client, url string) error {
	resp, err := client.Get(url)
	if err != nil {
		return err
	}
	return resp.Body.Close()
}

func TestEgressMetadataIPBlocked(t *testing.T) {
	client := newEgressGuard(nil).client()
	err := fetch(client, "http://169.254.169.254/latest/meta-data/")
	if err == nil || !strings.Contains(err.Error(), "169.254.169.254") || !strings.Contains(err.Error(), confAPIRemoteEgressAllow) {
		t.Fatalf("metadata fetch error = %v", err)
	}
}

func TestEgressRedirectToPrivateBlocked(t *testing.T) {
	// The first hop is allowlisted (it stands in for a public site); it
	// redirects to another loopback address that is not, as a redirect into the
	// cluster would.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://127.0.0.2:9/internal", http.StatusFound)
	}))
	defer srv.Close()
	client := newEgressGuard([]string{"127.0.0.1/32"}).client()
	err := fetch(client, srv.URL)
	if err == nil || !strings.Contains(err.Error(), "127.0.0.2") || !strings.Contains(err.Error(), "refused") {
		t.Fatalf("redirect error = %v", err)
	}
}

func TestEgressAllowlistedHostname(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("ok"))
	}))
	defer srv.Close()
	_, port, _ := net.SplitHostPort(strings.TrimPrefix(srv.URL, "http://"))

	if err := fetch(newEgressGuard(nil).client(), "http://localhost:"+port); err == nil {
		t.Fatal("localhost reachable without an allowlist entry")
	}
	if err := fetch(newEgressGuard([]string{"localhost"}).client(), "http://localhost:"+port); err != nil {
		t.Fatalf("allowlisted hostname: %v", err)
	}
	if err := fetch(newEgressGuard([]string{"127.0.0.0/8"}).client(), srv.URL); err != nil {
		t.Fatalf("allowlisted CIDR: %v", err)
	}
}

func TestEgressOnlyForRemotePrincipals(t *testing.T) {
	_, srv := startTestServer(t, testBackends())
	fallback := &http.Client{}
	if processing.HTTPClient(srv.egressContext(context.Background(), local), fallback) != fallback {
		t.Fatal("local principal got the guarded client")
	}
	guarded := processing.HTTPClient(srv.egressContext(context.Background(), alice), fallback)
	if guarded == fallback {
		t.Fatal("remote principal kept the unrestricted client")
	}
	// The local client still reaches a private (loopback) address.
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {}))
	defer target.Close()
	if err := fetch(fallback, target.URL); err != nil {
		t.Fatalf("local fetch: %v", err)
	}
	if err := fetch(guarded, target.URL); err == nil {
		t.Fatal("remote fetch reached loopback")
	}
}

// TestEgressThroughCrawl checks the guard reaches the real fetcher.
func TestEgressThroughCrawl(t *testing.T) {
	ctx := processing.WithHTTPClient(context.Background(), newEgressGuard(nil).client())
	_, _, _, err := processing.CrawlURL(ctx, "http://10.0.0.5/doc.html")
	if err == nil || !strings.Contains(err.Error(), "10.0.0.5") {
		t.Fatalf("crawl error = %v", err)
	}
}
