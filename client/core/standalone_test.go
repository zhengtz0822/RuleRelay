package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"rule-relay/internal/defaults"
	"rule-relay/internal/wire"
	"rule-relay/server/receiver"
)

func TestIndependentServer(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "receiver-data")
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, "through receiver") }))
	defer backend.Close()
	server, err := receiver.Open(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { server.Close() }()
	ctrl := httptest.NewUnstartedServer(nil)
	ctrl.Config.Handler = server.Admin(ctrl.Listener.Addr().String(), fstest.MapFS{})
	ctrl.Start()
	defer ctrl.Close()
	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar, Timeout: 5 * time.Second}
	admin := func(path string, v any, code int, out any) {
		t.Helper()
		method := "GET"
		if v != nil {
			method = "POST"
		}
		b, _ := json.Marshal(v)
		req, _ := http.NewRequest(method, ctrl.URL+"/api/"+path, bytes.NewReader(b))
		req.Header.Set("X-RuleRelay", "1")
		req.Header.Set("Content-Type", "application/json")
		res, e := client.Do(req)
		if e != nil {
			t.Fatal(e)
		}
		defer res.Body.Close()
		if res.StatusCode != code {
			msg, _ := io.ReadAll(res.Body)
			t.Fatalf("%s status %d: %.180s", path, res.StatusCode, msg)
		}
		if out != nil {
			if e = json.NewDecoder(res.Body).Decode(out); e != nil {
				t.Fatal(e)
			}
		}
	}
	admin("status", nil, 401, nil)
	code, err := os.ReadFile(filepath.Join(dir, "setup.txt"))
	if err != nil {
		t.Fatal(err)
	}
	type data = map[string]any
	admin("login", data{"code": string(code), "password": "admin.for.test"}, 200, nil)
	if _, err = os.Stat(filepath.Join(dir, "setup.txt")); !os.IsNotExist(err) {
		t.Fatal("setup code survived")
	}
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := listener.Addr().String()
	listener.Close()
	admin("network", data{"listen": addr, "address": "receiver.test:9443", "forward": addr}, 200, nil)
	user := data{"op": "save", "name": "test", "username": "tester", "password": "local.client.123", "enabled": true, "targets": data{"lab.test:80": backend.Listener.Addr().String()}}
	admin("peer", user, 200, nil)
	var invitation struct {
		Link string
		File struct {
			Token, Certificate, Address, TlsServerName string
			Version                                    int
		}
	}
	admin("invite", data{"id": 1}, 200, &invitation)
	if invitation.File.Version != 1 || invitation.File.Address != addr || invitation.File.TlsServerName != "receiver.test" || !strings.HasPrefix(invitation.Link, "rulerelay://invite/") {
		t.Fatal("legacy compatibility")
	}
	admin("run", data{"running": true}, 200, nil)
	path := filepath.Join(dir, "ca.pem")
	if err = os.WriteFile(path, []byte(invitation.File.Certificate), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("RR_TEST_TOKEN", invitation.File.Token)
	cfg := clientConfig{SyncRules: true, Rules: defaults.Rules(), DefaultAction: direct, Relay: relayConnection{Address: addr, ServerName: "receiver.test", TokenEnv: "RR_TEST_TOKEN", CAFile: path}}
	link, err := newRelayLink(cfg.Relay, &net.Dialer{})
	if err != nil {
		t.Fatal(err)
	}
	tr := &http.Transport{TLSClientConfig: link.dialer.Config.Clone()}
	defer tr.CloseIdleConnections()
	dataClient := &http.Client{Transport: tr, Timeout: 4 * time.Second}
	login := func(password string, code int) string {
		b, _ := json.Marshal(data{"username": "tester", "password": password})
		res, e := dataClient.Post("https://"+addr+"/v1/login", "application/json", bytes.NewReader(b))
		if e != nil {
			t.Fatal(e)
		}
		defer res.Body.Close()
		if res.StatusCode != code {
			t.Fatalf("login status %d", res.StatusCode)
		}
		var reply struct {
			Token   string
			Rules   []rule
			Version string
		}
		if code == 200 {
			if e = json.NewDecoder(res.Body).Decode(&reply); e != nil || len(reply.Token) != 64 || reply.Version != wire.Version(reply.Rules) {
				t.Fatal("invalid login response")
			}
		}
		return reply.Token
	}
	login("incorrect", 401)
	token := login("local.client.123", 200)
	if token == invitation.File.Token {
		t.Fatal("shared account token")
	}
	t.Setenv("RR_TEST_TOKEN", token)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if snapshot, e := cfg.initialSync(ctx); e != nil || snapshot != nil {
		t.Fatalf("expected 304: %v", e)
	}
	first := wire.Version(cfg.Rules)
	admin("rules", wire.Snapshot{Version: first, Rules: []rule{{Host: "bad/path", Action: relay}}}, 400, nil)
	next := wire.Snapshot{Version: first, Rules: []rule{{Host: "lab.test", Port: 80, Action: relay}}}
	admin("rules", next, 200, nil)
	admin("rules", next, 400, nil)
	snap, e := cfg.initialSync(ctx)
	if e != nil || snap == nil || len(cfg.Rules) != 1 {
		t.Fatalf("initial sync: %v", e)
	}
	app := startTestClient(t, cfg, nil)
	req, _ := http.NewRequest("GET", "http://lab.test/", nil)
	checkResponse(t, app, req, 200, "through receiver")
	link, err = newRelayLink(cfg.Relay, &net.Dialer{})
	if err != nil {
		t.Fatal(err)
	}
	link.version.Store(&snap.Version)
	if e = link.postPresence(ctx, tr, wire.Report{Session: strings.Repeat("ab", 16), Fields: wire.Fields{Nickname: "设备一"}}); e != nil {
		t.Fatal(e)
	}
	var status struct {
		Devices     []receiver.PresenceEvent
		Fingerprint string
	}
	admin("status", nil, 200, &status)
	if len(status.Devices) != 1 || status.Devices[0].Version != snap.Version {
		t.Fatal("missing sync receipt")
	}
	if _, e = link.dial(ctx, mustTarget(t, "forbidden.test:443")); e == nil {
		t.Fatal("unauthorized target")
	}
	admin("invite", data{"id": 1}, 200, &invitation)
	if invitation.File.Version != 2 {
		t.Fatal("missing v2 invite")
	}
	ctrl.Close()
	server.Close()
	reopened, e := receiver.Open(dir, "")
	if e != nil {
		t.Fatal(e)
	}
	server = reopened
	ctrl = httptest.NewUnstartedServer(nil)
	ctrl.Config.Handler = server.Admin(ctrl.Listener.Addr().String(), fstest.MapFS{})
	ctrl.Start()
	defer ctrl.Close()
	admin("status", nil, 401, nil)
	admin("login", data{"password": "admin.for.test"}, 200, nil)
	var after struct {
		Fingerprint, Version string
		Running              bool
	}
	admin("status", nil, 200, &after)
	if after.Fingerprint != status.Fingerprint || !after.Running || after.Version != snap.Version {
		t.Fatal("failed persistence")
	}
	conn, e := link.dial(ctx, mustTarget(t, "lab.test:80"))
	if e != nil {
		t.Fatal(e)
	}
	defer conn.Close()
	user["id"] = 1
	user["password"] = "new.test.password"
	admin("peer", user, 200, nil)
	conn.SetReadDeadline(time.Now().Add(time.Second))
	if _, e = conn.Read(make([]byte, 1)); e == nil || os.IsTimeout(e) {
		t.Fatal("revoked tunnel survived")
	}
	if _, e = link.checkRules(ctx, ""); e != revoked {
		t.Fatalf("revocation: %v", e)
	}
	admin("run", data{"running": false}, 200, nil)
}

func TestSyncRejectsInvalidDigest(t *testing.T) {
	server, cert := startTestRelay(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(wire.Snapshot{Version: "wrong", Rules: []rule{{Host: "changed.test", Action: relay}}})
	}))
	t.Setenv("RR_TEST_TOKEN", strings.Repeat("a", 64))
	cfg := clientConfig{SyncRules: true, DefaultAction: direct, Relay: relayConnection{Address: server.Listener.Addr().String(), CAFile: cert, TokenEnv: "RR_TEST_TOKEN"}, Rules: []rule{{Host: "original.test", Action: block}}}
	snap, err := cfg.initialSync(context.Background())
	if err != nil || snap != nil || cfg.Rules[0].Host != "original.test" {
		t.Fatal("accepted corrupt policy")
	}
}
