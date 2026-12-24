package main

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestForwarding(t *testing.T) {
	var directHits atomic.Int32
	directOrigin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		directHits.Add(1)
		fmt.Fprint(w, "direct target")
	}))
	defer directOrigin.Close()
	plainOrigin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Proxy-Authorization") != "" {
			t.Error("proxy authorization reached the HTTP backend")
		}
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("reading request body: %v", err)
		}
		fmt.Fprintf(w, "%s %s %s %s", r.Method, r.Host, r.URL.RequestURI(), body)
	}))
	defer plainOrigin.Close()
	secureOrigin := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, "HTTPS target, TLS %t, path %s", r.TLS != nil, r.URL.Path)
	}))
	defer secureOrigin.Close()

	plainTarget := mustTarget(t, "lab.test:80")
	offlineTarget := mustTarget(t, "offline.test:80")
	secureTarget := mustTarget(t, "127.0.0.1:1")
	directTarget := mustTarget(t, directOrigin.Listener.Addr().String())
	token := strings.Repeat("1a", 32)
	t.Setenv("TEST_RULE_RELAY_TOKEN", token)
	permissions := map[[32]byte]relayAccess{
		sha256.Sum256([]byte(token)): {
			ID: 1, Name: "Participant 1",
			Targets: map[target]target{
				plainTarget:   mustTarget(t, plainOrigin.Listener.Addr().String()),
				offlineTarget: mustTarget(t, plainOrigin.Listener.Addr().String()),
				secureTarget:  mustTarget(t, secureOrigin.Listener.Addr().String()),
			},
		},
	}
	relayServer, certPath := startTestRelay(t, newRelayHandler(permissions, nil))
	config := clientConfig{
		Relay: relayConnection{
			Address:  relayServer.Listener.Addr().String(),
			TokenEnv: "TEST_RULE_RELAY_TOKEN",
			CAFile:   certPath,
		},
		Rules: []rule{
			{Host: "lab.test", Port: 80, Action: relay},
			{Host: "offline.test", Port: 80, Action: relay},
			{Host: "*.blocked.test", Action: block},
			{Host: secureTarget.Host, Port: secureTarget.Port, Action: relay},
		},
		DefaultAction: direct,
	}
	originRoots := x509.NewCertPool()
	originRoots.AddCert(secureOrigin.Certificate())
	app := startTestClient(t, config, originRoots)

	request, err := http.NewRequest(http.MethodPost, "http://LAB.TEST/upload?raw=x;y", strings.NewReader("content"))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Proxy-Authorization", "secret for the local proxy")
	checkResponse(t, app, request, http.StatusOK, "POST LAB.TEST /upload?raw=x;y content")
	request, _ = http.NewRequest(http.MethodGet, "https://"+secureTarget.String()+"/tls", nil)
	checkResponse(t, app, request, http.StatusOK, "HTTPS target, TLS true, path /tls")
	request, _ = http.NewRequest(http.MethodGet, directOrigin.URL, nil)
	checkResponse(t, app, request, http.StatusOK, "direct target")
	request, _ = http.NewRequest(http.MethodGet, "http://one.blocked.test/", nil)
	checkResponse(t, app, request, http.StatusForbidden, "blocked by client rule")

	t.Run("denied relay target cannot fall back to direct", func(t *testing.T) {
		deniedConfig := config
		deniedConfig.Rules = []rule{{Host: directTarget.Host, Port: directTarget.Port, Action: relay}}
		app := startTestClient(t, deniedConfig, nil)
		request, _ := http.NewRequest(http.MethodGet, directOrigin.URL, nil)
		checkResponse(t, app, request, http.StatusBadGateway, "upstream HTTP request failed")
		if hits := directHits.Load(); hits != 1 {
			t.Fatalf("direct target got %d requests, expected only the original direct request", hits)
		}
	})
	t.Run("relay requires the authorized token", func(t *testing.T) {
		t.Setenv("TEST_RULE_RELAY_TOKEN", strings.Repeat("2b", 32))
		link, err := newRelayLink(config.Relay, &net.Dialer{Timeout: time.Second})
		if err != nil {
			t.Fatal(err)
		}
		connection, err := link.dial(context.Background(), plainTarget)
		if connection != nil {
			connection.Close()
		}
		if err == nil || !strings.Contains(err.Error(), "HTTP 407") {
			t.Fatalf("expected relay authentication rejection, got %v", err)
		}
	})
	t.Run("relay certificate must match its address", func(t *testing.T) {
		wrongServer, wrongCert := startTestRelayForHost(t, "wrong.test", newRelayHandler(permissions, nil))
		wrongConfig := config.Relay
		wrongConfig.Address = wrongServer.Listener.Addr().String()
		wrongConfig.CAFile = wrongCert
		link, err := newRelayLink(wrongConfig, &net.Dialer{Timeout: time.Second})
		if err != nil {
			t.Fatal(err)
		}
		connection, err := link.dial(context.Background(), plainTarget)
		if connection != nil {
			connection.Close()
		}
		if err == nil || !strings.Contains(err.Error(), "x509:") {
			t.Fatalf("expected certificate rejection, got %v", err)
		}
	})
	relayServer.Close()
	request, _ = http.NewRequest(http.MethodGet, "http://offline.test/", nil)
	app.CloseIdleConnections()
	checkResponse(t, app, request, http.StatusBadGateway, "upstream HTTP request failed")
}

func TestSharedRelayRules(t *testing.T) {
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, "shared rule target")
	}))
	defer origin.Close()
	backend := mustTarget(t, origin.Listener.Addr().String())
	mapped := mustTarget(t, "api.example.test:8443")
	denied := mustTarget(t, "private.example.test:8443")
	outOfScope := mustTarget(t, "example.test:8443")
	const tokenEnv = "TEST_SHARED_RELAY_TOKEN"
	t.Setenv(tokenEnv, strings.Repeat("3c", 32))
	config := relayConfig{
		Listen: "127.0.0.1:9443", TLSCertFile: "cert.pem", TLSKeyFile: "key.pem",
		Rules: []rule{
			{Host: "private.example.test", Action: direct},
			{Host: "*.EXAMPLE.TEST", Action: relay},
			{Host: backend.Host, Action: relay},
		},
		Clients: []relayClient{
			{Name: "Default", TokenEnv: tokenEnv},
		},
	}
	path := filepath.Join(t.TempDir(), "relay.json")
	writeConfig := func() {
		t.Helper()
		data, err := json.Marshal(config)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	writeConfig()
	if _, _, err := loadRelayConfig(path); err != nil {
		t.Fatalf("shared rules should work without manual mappings: %v", err)
	}
	config.Clients[0].Targets = map[string]string{
		mapped.String():     backend.String(),
		denied.String():     backend.String(),
		outOfScope.String(): backend.String(),
	}
	writeConfig()
	loaded, permissions, err := loadRelayConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	access := permissions[sha256.Sum256([]byte(os.Getenv(tokenEnv)))]
	for _, address := range []string{"test.example.test:443", "nested.test.example.test:2222"} {
		destination := mustTarget(t, address)
		if upstream, allowed := access.Upstream(destination); !allowed || upstream != destination {
			t.Fatalf("shared wildcard rule should allow %s at original address, got %v %t", destination, upstream, allowed)
		}
	}
	for _, address := range []string{denied.String(), outOfScope.String(), "notexample.test:443"} {
		if _, allowed := access.Upstream(mustTarget(t, address)); allowed {
			t.Fatalf("out-of-scope target was allowed: %s", address)
		}
	}
	server, certificate := startTestRelay(t, newRelayHandler(permissions, nil))
	client := clientConfig{
		Relay:         relayConnection{Address: server.Listener.Addr().String(), TokenEnv: tokenEnv, CAFile: certificate},
		Rules:         loaded.Rules,
		DefaultAction: direct,
	}
	app := startTestClient(t, client, nil)
	for _, address := range []string{origin.URL, "http://" + mapped.String()} {
		request, _ := http.NewRequest(http.MethodGet, address, nil)
		checkResponse(t, app, request, http.StatusOK, "shared rule target")
	}
	link, err := newRelayLink(client.Relay, &net.Dialer{Timeout: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	for _, destination := range []target{denied, outOfScope} {
		connection, err := link.dial(context.Background(), destination)
		if connection != nil {
			connection.Close()
		}
		if err == nil || !strings.Contains(err.Error(), "HTTP 403") {
			t.Fatalf("expected relay to refuse %s, got %v", destination, err)
		}
	}
}

func TestRelayViaTCPForwarder(t *testing.T) {
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, "forwarded relay target")
	}))
	defer origin.Close()
	requested := mustTarget(t, "lab.test:80")
	const tokenEnv = "TEST_FORWARDER_RELAY_TOKEN"
	token := strings.Repeat("5d", 32)
	t.Setenv(tokenEnv, token)
	const certificateHost = "192.0.2.53"
	receiver, certificate := startTestRelayForHost(t, certificateHost, newRelayHandler(map[[32]byte]relayAccess{
		sha256.Sum256([]byte(token)): {
			ID: 1, Name: "Forwarded participant", Targets: map[target]target{requested: mustTarget(t, origin.Listener.Addr().String())},
		},
	}, nil))
	forwarder, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { forwarder.Close() })
	go func() {
		for {
			incoming, err := forwarder.Accept()
			if err != nil {
				return
			}
			go func() {
				defer incoming.Close()
				outgoing, err := net.DialTimeout("tcp", receiver.Listener.Addr().String(), time.Second)
				if err != nil {
					return
				}
				defer outgoing.Close()
				splice(incoming, outgoing)
			}()
		}
	}()
	config := clientConfig{
		Relay: relayConnection{Address: forwarder.Addr().String(), ServerName: certificateHost, TokenEnv: tokenEnv, CAFile: certificate},
		Rules: []rule{{Host: requested.Host, Port: requested.Port, Action: relay}}, DefaultAction: direct,
	}
	app := startTestClient(t, config, nil)
	request, _ := http.NewRequest(http.MethodGet, "http://lab.test/", nil)
	checkResponse(t, app, request, http.StatusOK, "forwarded relay target")

	pinned := config.Relay
	pinned.dialAddress = forwarder.Addr().String()
	link, err := newRelayLink(pinned, &net.Dialer{Timeout: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	connection, err := link.dial(context.Background(), requested)
	if err != nil {
		t.Fatalf("pinned TCP path should still validate the receiver identity: %v", err)
	}
	connection.Close()

	pinned.ServerName = "198.51.100.49"
	wrong, err := newRelayLink(pinned, &net.Dialer{Timeout: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	connection, err = wrong.dial(context.Background(), requested)
	if connection != nil {
		connection.Close()
	}
	if err == nil || !strings.Contains(err.Error(), "x509:") {
		t.Fatalf("expected the wrong TLS identity to be rejected, got %v", err)
	}
}

func mustTarget(t *testing.T, address string) target {
	t.Helper()
	destination, err := parseTarget(address)
	if err != nil {
		t.Fatal(err)
	}
	return destination
}

func startTestRelay(t *testing.T, handler http.Handler) (*httptest.Server, string) {
	t.Helper()
	return startTestRelayForHost(t, "127.0.0.1", handler)
}

func startTestRelayForHost(t *testing.T, host string, handler http.Handler) (*httptest.Server, string) {
	t.Helper()
	dir := t.TempDir()
	certPath := filepath.Join(dir, "cert.pem")
	keyPath := filepath.Join(dir, "key.pem")
	if err := createCertificate(host, certPath, keyPath); err != nil {
		t.Fatal(err)
	}
	pair, err := tls.LoadX509KeyPair(certPath, keyPath)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewUnstartedServer(handler)
	server.TLS = &tls.Config{Certificates: []tls.Certificate{pair}, MinVersion: tls.VersionTLS13}
	server.StartTLS()
	t.Cleanup(server.Close)
	return server, certPath
}

func startTestClient(t *testing.T, config clientConfig, roots *x509.CertPool) *http.Client {
	t.Helper()
	handler, _, err := newClientHandler(config)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	proxy, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	app := &http.Client{
		Timeout: 5 * time.Second,
		Transport: &http.Transport{
			Proxy:           http.ProxyURL(proxy),
			TLSClientConfig: &tls.Config{RootCAs: roots},
		},
	}
	t.Cleanup(app.CloseIdleConnections)
	return app
}

func checkResponse(t *testing.T, app *http.Client, request *http.Request, status int, content string) {
	t.Helper()
	response, err := app.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != status || !strings.Contains(string(body), content) {
		t.Fatalf("expected HTTP %d with %q, got HTTP %d with %q", status, content, response.StatusCode, body)
	}
}
