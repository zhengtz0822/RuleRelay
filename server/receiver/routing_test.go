package receiver

import (
	"bufio"
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"rule-relay/internal/wire"
)

func routeAdmin(t *testing.T, s *Service, path string, body any, code int) {
	t.Helper()

	raw, _ := json.Marshal(body)
	req := httptest.NewRequest("POST", "http://127.0.0.1:8765/api/"+path, strings.NewReader(string(raw)))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-RuleRelay", "1")
	req.AddCookie(&http.Cookie{Name: "rr_admin", Value: "testsession"})
	r := httptest.NewRecorder()
	s.Admin("127.0.0.1:8765", nil).ServeHTTP(r, req)
	if r.Code != code {
		t.Fatalf("%s got %d want %d: %s", path, r.Code, code, r.Body.String())
	}
}

func TestRouteAutoProbe(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "data"), "")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var outage, mainHits, backupHits atomic.Int32
	probe := func(level int32, hits *atomic.Int32) vmessLine {
		h := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			hits.Add(1)
			if outage.Load() >= level {
				w.WriteHeader(503)
				return
			}
			w.WriteHeader(204)
		}))
		t.Cleanup(h.Close)
		s.checks.roots.AddCert(h.Certificate())
		return loopNode(t, fmt.Sprint(level), "tcp", h.Listener.Addr().String())
	}
	s.checks.roots = x509.NewCertPool()
	a, b := probe(1, &mainHits), probe(2, &backupHits)
	next := s.st
	next.Lines = lineConfig{Nodes: []vmessLine{a, b}, ProbeURL: "https://example.com/probe"}
	plan := routePlan{Primary: a.ID, Backups: []string{b.ID}}
	next.Groups = []routeGroup{{ID: "g", Name: "group", Plan: plan}}
	for i := 1; i <= 2; i++ {
		u := peer{PeerView: PeerView{ID: i, Name: fmt.Sprint(i), Enabled: true}, Token: randomHex(32), GroupID: "g"}
		if i == 2 {
			u.Plan = plan
		}
		next.Peers = append(next.Peers, u)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.data = &http.Server{}
	defer func() { s.data = nil }()
	if err := s.save(next); err != nil {
		t.Fatal(err)
	}
	if !s.st.needsChecks() {
		t.Fatal("group probes depend on global switch")
	}
	round := func(unhealthy int32, want string) {
		t.Helper()
		outage.Store(unhealthy)
		if err := s.beginCheck("", true); err != nil {
			t.Fatal(err)
		}
		deadline := time.Now().Add(8 * time.Second)
		for s.checks.abort != nil {
			if time.Now().After(deadline) {
				t.Fatal("probe round stalled")
			}
			s.mu.Unlock()
			time.Sleep(5 * time.Millisecond)
			s.mu.Lock()
		}
		for _, id := range []int{1, 2} {
			l := s.policy.routes[id].out.line
			if l == nil || l.ID != want {
				t.Fatalf("wrong exit after %d failures for peer %d", unhealthy, id)
			}
		}
	}
	round(1, b.ID)
	round(2, b.ID)
	round(0, a.ID)
	if mainHits.Load() != 3 || backupHits.Load() != 2 {
		t.Fatal("duplicate or unnecessary probe")
	}
}

func TestRouteLive(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "data"), "")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	s.adminSessions["testsession"] = time.Now().Add(time.Hour)
	a, b, c := loopNode(t, "A", "tcp", ""), loopNode(t, "B", "ws", ""), loopNode(t, "C", "tcp", "")
	next := s.st
	next.Lines = lineConfig{Nodes: []vmessLine{a, b, c}, Selected: a.ID}
	next.Rules = []wire.Rule{{Host: "lab.test", Port: 443, Action: wire.Relay}}
	for i := 1; i <= 3; i++ {
		next.Peers = append(next.Peers, peer{PeerView: PeerView{ID: i, Name: fmt.Sprintf("user%d", i), Enabled: true, Targets: map[string]string{"lab.test:443": "private.test:8443"}}, Token: randomHex(32)})
	}
	if err = s.save(next); err != nil {
		t.Fatal(err)
	}
	routeAdmin(t, s, "groups", routeRequest{Op: "save", Name: "Dev", Primary: b.ID, Backups: []string{a.ID}, Members: []int{2, 3}}, 200)
	gid := s.st.Groups[0].ID
	routeAdmin(t, s, "groups", routeRequest{Op: "remove", ID: gid}, 400)
	routeAdmin(t, s, "groups", routeRequest{Op: "save", Name: "dev", Primary: a.ID}, 400)
	routeAdmin(t, s, "routing", routeRequest{Op: "save", PeerID: 3, GroupID: gid, Primary: c.ID}, 200)
	routeAdmin(t, s, "routing", routeRequest{Op: "save", PeerID: 2, GroupID: "missing"}, 400)
	if adminRequest(s, true, "delete", map[string]string{"id": c.ID}).Code != 400 {
		t.Fatal("removed an assigned node")
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { s.handleData(nil, w, r, nil) }))
	defer srv.Close()
	connect := func(peer int) net.Conn {
		n, err := net.DialTimeout("tcp", srv.Listener.Addr().String(), time.Second)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { n.Close() })
		n.SetDeadline(time.Now().Add(15 * time.Second))
		fmt.Fprintf(n, "CONNECT lab.test:443 HTTP/1.1\r\nHost: lab.test:443\r\nProxy-Authorization: Bearer %s\r\n\r\n", next.Peers[peer-1].Token)
		resp, err := http.ReadResponse(bufio.NewReader(n), nil)
		if err != nil || resp.StatusCode != 200 {
			t.Fatal(err)
		}
		return n
	}
	check := func(n net.Conn, want string) {
		_, _ = n.Write([]byte("!"))
		b := make([]byte, 2)
		if _, err := io.ReadFull(n, b); err != nil || string(b) != want+"!" {
			t.Fatalf("got %s expected %s %v", b, want, err)
		}
	}
	first, group, personal := connect(1), connect(2), connect(3)
	defer first.Close()
	defer group.Close()
	defer personal.Close()
	check(first, "A")
	check(group, "B")
	check(personal, "C")
	routeAdmin(t, s, "groups", routeRequest{Op: "save", Name: "Ops", Primary: a.ID, Members: []int{3}}, 200)
	ops := s.st.Groups[1].ID
	if s.st.Peers[2].GroupID != ops || s.policy.routes[3].out.line.ID != c.ID {
		t.Fatal("moving groups changed the personal override")
	}
	routeAdmin(t, s, "routing", routeRequest{Op: "save", PeerID: 3, GroupID: gid}, 200)
	routeAdmin(t, s, "groups", routeRequest{Op: "remove", ID: ops}, 200)
	inherited := connect(3)
	defer inherited.Close()
	check(inherited, "B")
	check(personal, "C")
	s.mu.Lock()
	view := s.routingStatus()[3].(map[string]any)
	if len(view["live"].(map[string]int)) != 2 || view["effectiveId"] != b.ID {
		t.Error("live and configured exits not distinguished")
	}
	s.mu.Unlock()
	personal.Close()
	deadline := time.Now().Add(2 * time.Second)
	for {
		s.mu.Lock()
		n := len(s.routingStatus()[3].(map[string]any)["live"].(map[string]int))
		s.mu.Unlock()
		if n == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("closed stream retained")
		}
		time.Sleep(5 * time.Millisecond)
	}
	routeAdmin(t, s, "groups", routeRequest{Op: "save", ID: gid, Name: "Dev", Primary: b.ID, Members: []int{}}, 200)
	routeAdmin(t, s, "groups", routeRequest{Op: "remove", ID: gid}, 200)
	check(inherited, "B")
	routeAdmin(t, s, "peer", map[string]any{"op": "rotate", "id": 3}, 200)
	_ = inherited.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err := inherited.Read(make([]byte, 1)); err == nil || errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatal("previously assigned tunnel did not close on revocation")
	}
	check(group, "B")
}

func TestRouteMigrationAndIsolation(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "data")
	s, err := Open(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	legacy := s.st
	legacy.Lines.Subscription = subscription{URL: testFeedURL}
	legacy.Lines.Nodes = []vmessLine{{ID: "legacy", Name: "original", Subscribed: true}}
	legacy.Lines.Selected = "legacy"
	if err = s.db.save(legacy); err != nil {
		t.Fatal(err)
	}
	s.Close()
	s, err = Open(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if s != nil {
			s.Close()
		}
	}()
	s.adminSessions["testsession"] = time.Now().Add(time.Hour)
	if len(s.st.Lines.Feeds) != 1 || s.st.Lines.Subscription.URL != "" || s.policy.exit.line.ID != "legacy" {
		t.Fatal("legacy lost")
	}
	old := s.st.Lines.Feeds[0]
	if s.st.Lines.Nodes[0].Source != old.ID {
		t.Fatal("legacy source not linked")
	}
	s.feed.client = fixtureClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/fail" {
			http.Error(w, "no", 503)
			return
		}
		_, _ = io.WriteString(w, share("N", "node.example.test:443", "tcp"))
	})
	save := func(name, url string) {
		t.Helper()
		r := adminRequest(s, true, "subscription", map[string]any{"name": name, "url": url, "hours": 0})
		if r.Code != 200 {
			t.Fatal(r.Body.String())
		}
	}
	save("Second", "https://example.com/second")
	save("Third", "https://example.com/third")
	cfg := feedSnapshot(t, s)
	if len(cfg.Feeds) != 3 || len(cfg.Nodes) != 3 {
		t.Fatal("feeds overwritten or cross-source deduplication")
	}
	second, third := cfg.Feeds[1], cfg.Feeds[2]
	if adminRequest(s, true, "subscription/refresh", map[string]string{"id": second.ID}).Code != 200 {
		t.Fatal("refresh second")
	}
	if after := feedSnapshot(t, s); !slices.Equal(after.Nodes, cfg.Nodes) {
		t.Fatal("unchanged feed reordered nodes")
	}
	for _, f := range cfg.Feeds {
		if f.Error != "" {
			t.Fatal(f.Error)
		}
	}
	if adminRequest(s, true, "subscription/refresh", nil).Code != 400 {
		t.Fatal("ambiguous refresh")
	}
	if adminRequest(s, true, "subscription", map[string]any{"id": third.ID, "url": "https://example.com/fail"}).Code != 200 {
		t.Fatal("edit")
	}
	cfg = feedSnapshot(t, s)
	if cfg.Feeds[2].Error == "" || cfg.Feeds[1].Error != "" || len(cfg.Nodes) != 3 {
		t.Fatal("failure leaked to other feed")
	}
	next := s.st
	backup := vmessLine{ID: "backup", Name: "standby", Subscribed: true, Source: old.ID}
	next.Lines.Nodes = append(slices.Clone(cfg.Nodes), backup)
	next.Lines.Auto = true
	next.Peers = []peer{{PeerView: PeerView{ID: 1, Name: "p", Enabled: true}, Token: randomHex(32)}}
	if err := s.save(next); err != nil {
		t.Fatal(err)
	}
	other := cfg.Nodes[slices.IndexFunc(cfg.Nodes, func(l vmessLine) bool { return l.Source == second.ID })]
	routeAdmin(t, s, "groups", routeRequest{Op: "save", Name: "bad", Primary: "legacy", Backups: []string{other.ID}}, 400)
	routeAdmin(t, s, "routing", routeRequest{Op: "save", PeerID: 1, Primary: "legacy", Backups: []string{other.ID}}, 400)
	routeAdmin(t, s, "groups", routeRequest{Op: "save", Name: "ok", Primary: "legacy", Backups: []string{"backup"}, Members: []int{1}}, 200)
	routeAdmin(t, s, "routing", routeRequest{Op: "save", PeerID: 1, GroupID: s.st.Groups[0].ID, Primary: "backup", Backups: []string{"legacy"}}, 200)
	s.mu.Lock()
	s.checks.pending = map[string]bool{}
	s.data = &http.Server{}
	var queue []vmessLine
	s.finishAutoBatch(context.Background(), s.st.Lines, []vmessLine{cfg.Nodes[0]}, []measurement{{Error: "fail"}}, &queue)
	if len(queue) != 1 || queue[0].ID != "backup" {
		t.Error("global failover crossed sources")
	}
	s.data = nil
	ok := measurement{Latency: 50}
	fail := measurement{Error: "timeout"}
	s.applyRouteHealth(map[string]measurement{"legacy": fail, "backup": ok, other.ID: {Latency: 1}})
	if s.st.Groups[0].Plan.chosen() != "backup" || s.policy.routes[1].out.line.ID != "backup" {
		t.Error("group fallback")
	}
	s.applyRouteHealth(map[string]measurement{"legacy": fail, "backup": fail, other.ID: ok})
	if s.st.Groups[0].Plan.chosen() != "backup" || s.policy.routes[1].out.line.ID != "backup" {
		t.Error("failed over outside approved list")
	}
	s.applyRouteHealth(map[string]measurement{"legacy": ok, "backup": fail})
	if s.st.Groups[0].Plan.chosen() != "legacy" || s.policy.routes[1].out.line.ID != "legacy" {
		t.Error("priority/recovery failed")
	}
	if err = s.selectLine(other.ID, "select"); err != nil {
		t.Error(err)
	}
	s.mu.Unlock()
	if adminRequest(s, true, "subscription/delete", map[string]string{"id": old.ID}).Code != 400 {
		t.Fatal("removed referenced feed")
	}
	if adminRequest(s, true, "subscription/delete", map[string]string{"id": third.ID}).Code != 200 {
		t.Fatal("could not remove unused feed")
	}
	s.Close()
	s = nil
	s, err = Open(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(s.st.Lines.Feeds) != 2 || s.st.Lines.Feeds[0].ID != old.ID || s.st.Lines.Selected != other.ID || s.policy.routes[1].out.line.ID != "legacy" || len(s.st.Groups) != 1 {
		t.Fatal("restart lost effective assignment")
	}
}
