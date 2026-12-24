package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

// This opt-in test only installs routes for synthetic addresses. It leaves system DNS settings in place.
func TestWindowsTUN(t *testing.T) {
	testWindowsNetworkCore(t, true)
}

func TestWindowsNetworkCoreRouting(t *testing.T) {
	testWindowsNetworkCore(t, false)
}

func TestTunAddressReadiness(t *testing.T) {
	actual := []netip.Prefix{netip.MustParsePrefix("198.18.0.0/30")}
	if !hasExpectedTunAddresses(actual, actual) || hasExpectedTunAddresses([]netip.Prefix{netip.MustParsePrefix("198.19.255.1/30")}, actual) {
		t.Fatal("TUN readiness must use the effective IPv4 address reported by the network core")
	}
	if hasExpectedTunAddresses(nil, actual) || hasExpectedTunAddresses(actual, nil) {
		t.Fatal("TUN readiness requires an observed and an expected IPv4 address")
	}
	profile := tunConfig(clientConfig{DefaultAction: direct}, 8780, "", "", nil, []string{"system"})
	tunSettings := profile["tun"].(map[string]any)
	if _, exists := tunSettings["inet4-address"]; exists {
		t.Fatal("top-level inet4-address must not be emitted for Mihomo 1.19.34")
	}
	if route := tunSettings["route-address"].([]string)[0]; route != netip.MustParsePrefix(fakeIPv4).Masked().String() {
		t.Fatalf("fake-IP route must cover the masked DNS pool, got %s", route)
	}
}

func testWindowsNetworkCore(t *testing.T, useTun bool) {
	t.Helper()
	engine := os.Getenv("RULE_RELAY_TEST_TUN_CORE")
	if engine == "" {
		t.Skip("requires a packaged network core")
	}
	if useTun && (!windows.GetCurrentProcessToken().IsElevated() || tunAdapterActive()) {
		t.Skip("requires an elevated test process and an inactive RuleRelay adapter")
	}
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, "reached the relay fixture")
	}))
	defer origin.Close()
	upstream := mustTarget(t, origin.Listener.Addr().String())
	literal := mustTarget(t, "198.19.254.23:80")
	domain := mustTarget(t, "tun-lab.test:80")
	token := strings.Repeat("e4", 32)
	t.Setenv("TEST_TUN_TOKEN", token)
	remote, certificate := startTestRelay(t, newRelayHandler(map[[32]byte]relayAccess{
		sha256.Sum256([]byte(token)): {ID: 1, Name: "TUN test", Targets: map[target]target{literal: upstream, domain: upstream}},
	}, nil))
	config := clientConfig{DefaultAction: direct,
		Relay: relayConnection{Address: remote.Listener.Addr().String(), CAFile: certificate, TokenEnv: "TEST_TUN_TOKEN"},
		Rules: []rule{{Host: literal.Host, Port: literal.Port, Action: relay}, {Host: domain.Host, Port: domain.Port, Action: relay}},
	}
	handler, _, err := newClientHandler(tunBridgeConfig(config))
	if err != nil {
		t.Fatal(err)
	}
	bridge := httptest.NewServer(handler)
	defer bridge.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	// Use a small synthetic range distinct from the normal application's addresses.
	testFakeIPv4 := netip.MustParsePrefix("198.19.128.1/24")
	buildProfile := func(controller, key string) map[string]any {
		profile := tunConfig(config, bridge.Listener.Addr().(*net.TCPAddr).Port, controller, key, []string{"127.0.0.0/8", "::1/128"}, []string{"127.0.0.1"})
		profile["dns"].(map[string]any)["fake-ip-range"] = testFakeIPv4.String()
		tun := profile["tun"].(map[string]any)
		tun["dns-mode"] = "disabled"
		tun["route-address"].([]string)[0] = testFakeIPv4.Masked().String()
		return profile
	}
	checkRequests := func(transport *http.Transport) error {
		defer transport.CloseIdleConnections()
		client := &http.Client{Transport: transport, Timeout: 4 * time.Second}
		for _, endpoint := range []string{literal.String(), domain.String(), upstream.String()} {
			response, err := client.Get("http://" + endpoint)
			if err != nil {
				return err
			}
			body, err := io.ReadAll(response.Body)
			response.Body.Close()
			if err != nil || response.StatusCode != http.StatusOK || string(body) != "reached the relay fixture" {
				return fmt.Errorf("fixture request to %s returned HTTP %d, %s, %v", endpoint, response.StatusCode, body, err)
			}
		}
		return nil
	}
	if !useTun {
		listener, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		address := listener.Addr().String()
		port := listener.Addr().(*net.TCPAddr).Port
		listener.Close()
		control, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		controller := control.Addr().String()
		control.Close()
		const controllerKey = "test-tun-config"
		profile := buildProfile(controller, controllerKey)
		profile["mixed-port"] = port
		profile["bind-address"] = "127.0.0.1"
		data, err := json.Marshal(profile)
		if err != nil {
			t.Fatal(err)
		}
		directory := t.TempDir()
		path := filepath.Join(directory, "config.yaml")
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
		command := exec.CommandContext(ctx, engine, "-d", directory, "-f", path)
		command.Dir = filepath.Dir(engine)
		command.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW, HideWindow: true}
		command.Stdout, command.Stderr = os.Stderr, os.Stderr
		if err := command.Start(); err != nil {
			t.Fatal(err)
		}
		done := make(chan struct{})
		go func() { command.Wait(); close(done) }()
		defer func() { cancel(); <-done }()
		var effective effectiveTunConfig
		controllerClient := &http.Client{Timeout: time.Second, Transport: &http.Transport{}}
		defer controllerClient.CloseIdleConnections()
		if err := waitForTun(ctx, done, func() bool {
			var readErr error
			effective, readErr = readEffectiveTunConfig(controllerClient, controller, controllerKey)
			return readErr == nil
		}); err != nil {
			t.Fatal(err)
		}
		expected := []netip.Prefix{netip.PrefixFrom(testFakeIPv4.Addr(), 30)}
		if effective.Enable || effective.Device != tunDevice || !hasExpectedTunAddresses(expected, effective.Inet4Address) {
			t.Fatalf("unexpected effective Mihomo TUN config: %+v, expected IPv4 %v", effective, expected)
		}
		if err := waitForTun(ctx, done, func() bool {
			connection, err := net.DialTimeout("tcp4", address, time.Second)
			if err != nil {
				return false
			}
			connection.Close()
			return true
		}); err != nil {
			t.Fatal(err)
		}
		if err := checkRequests(&http.Transport{Proxy: http.ProxyURL(&url.URL{Scheme: "http", Host: address})}); err != nil {
			t.Fatal(err)
		}
		// Exercise the same authenticated live reload endpoint without installing routes.
		profile["rules"] = []string{"MATCH,REJECT"}
		if err := applyProfile(ctx, controllerClient, controller, controllerKey, profile); err != nil {
			t.Fatal(err)
		}
		if err := checkRequests(&http.Transport{Proxy: http.ProxyURL(&url.URL{Scheme: "http", Host: address})}); err == nil {
			t.Fatal("updated deny policy was not applied")
		}
		profile["rules"] = buildProfile(controller, controllerKey)["rules"]
		if err := applyProfile(ctx, controllerClient, controller, controllerKey, profile); err != nil {
			t.Fatal(err)
		}
		if err := checkRequests(&http.Transport{Proxy: http.ProxyURL(&url.URL{Scheme: "http", Host: address})}); err != nil {
			t.Fatal(err)
		}
		return
	}
	err = withTun(ctx, engine, buildProfile, func(_ <-chan struct{}) error {
		resolver := &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, net.JoinHostPort(testFakeIPv4.Addr().Next().String(), "53"))
		}}
		return checkRequests(&http.Transport{DialContext: (&net.Dialer{Resolver: resolver}).DialContext})
	})
	if err != nil {
		t.Fatal(err)
	}
	if tunAdapterActive() {
		t.Fatal("TUN interface still active after stopping the core")
	}
}
