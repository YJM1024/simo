package chat

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"reflect"
	"strings"
	"testing"
)

func TestUnitP9PublicDialUsesOnlyTheValidatedAddressSetAndReportsResolutionErrors(t *testing.T) {
	const host = "public-fixture.test"
	var endpoints []string
	m := &Module{webResolver: webResolveFunc(func(ctx context.Context, name string) ([]net.IPAddr, error) {
		if name != host {
			t.Fatalf("unexpected host lookup: %q", name)
		}
		if _, ok := ctx.Deadline(); !ok {
			t.Fatal("resolution had no deadline")
		}
		return []net.IPAddr{{IP: net.ParseIP("93.184.216.34")}, {IP: net.ParseIP("2606:4700:4700::1111")}}, nil
	})}
	m.webDial = func(_ context.Context, network, addr string) (net.Conn, error) {
		if network != "tcp" {
			t.Fatalf("network changed: %q", network)
		}
		endpoints = append(endpoints, addr)
		if len(endpoints) == 1 {
			return nil, errors.New("injected unreachable address")
		}
		left, right := net.Pipe()
		right.Close()
		return left, nil
	}
	connection, err := m.dialPublicWeb(t.Context(), "tcp", host+":443")
	if err != nil || connection == nil {
		t.Fatalf("the second validated address did not get a chance: %v", err)
	}
	connection.Close()
	if !reflect.DeepEqual(endpoints, []string{"93.184.216.34:443", "[2606:4700:4700::1111]:443"}) {
		t.Fatalf("the network dial used an unpinned or malformed target: %v", endpoints)
	}
	m.webResolver = webResolveFunc(func(context.Context, string) ([]net.IPAddr, error) { return nil, errors.New("offline") })
	if _, err := m.dialPublicWeb(t.Context(), "tcp", host+":443"); err == nil || !strings.Contains(err.Error(), "network_error") {
		t.Fatalf("unresolved public host succeeded: %v", err)
	}
	if len(endpoints) != 2 {
		t.Fatalf("network operation happened after failed resolution: %v", endpoints)
	}
}

func TestUnitP9SearchRejectsOversizedPagesAndFetchRejectsProtocolDowngrade(t *testing.T) {
	var requests []string
	sol30SetToolTransport(t, func(req *http.Request) (*http.Response, error) {
		requests = append(requests, req.URL.String())
		switch req.URL.Hostname() {
		case "html.duckduckgo.com":
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(strings.Repeat("x", maxFetchBytes+1)))}, nil
		case "www.bing.com":
			return &http.Response{StatusCode: 503, Body: http.NoBody}, nil
		case "93.184.216.34":
			return &http.Response{StatusCode: 302, Header: http.Header{"Location": {"http://93.184.216.34/report"}}, Body: http.NoBody}, nil
		}
		return nil, errors.New("unexpected fixture request")
	})
	m := &Module{}
	if _, err := m.fetchSearchPage(t.Context(), "://malformed"); err == nil {
		t.Fatal("malformed URL reached a provider")
	}
	if _, err := m.fetchSearchPage(t.Context(), "https://html.duckduckgo.com/html/"); err == nil || !strings.Contains(err.Error(), "大小上限") {
		t.Fatalf("oversized provider page returned as complete: %v", err)
	}
	out := m.toolWebSearch(t.Context(), map[string]any{"query": "ledger"})
	if !strings.Contains(out, "HTTP 503") || !strings.Contains(out, "network_error") || len(requests) != 3 || !strings.Contains(requests[2], "www.bing.com") {
		t.Fatalf("search did not retain actual provider failure: %q %v", out, requests)
	}
	out = m.toolWebFetch(t.Context(), map[string]any{"url": "https://93.184.216.34/forward"})
	if !strings.Contains(out, "拒绝重定向到明文地址") || len(requests) != 4 {
		t.Fatalf("HTTPS fetched an unencrypted target or lost the denial: %q %v", out, requests)
	}
}
