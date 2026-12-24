package receiver

import (
	"bufio"
	"bytes"
	"context"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	vmess "github.com/metacubex/sing-vmess"
	M "github.com/metacubex/sing/common/metadata"
	"rule-relay/internal/wire"
)

const testID = "9fc5d1be-57bb-4275-ab90-91612a08040a"

func share(name, addr, transport string) string {
	h, p, _ := net.SplitHostPort(addr)
	raw, _ := json.Marshal(map[string]any{"v": "2", "ps": name, "add": h, "port": p, "net": transport, "id": testID, "aid": 0, "path": "/privatews", "host": "edge.test"})
	return "vmess://" + base64.RawURLEncoding.EncodeToString(raw)
}

func TestLineImport(t *testing.T) {
	encoded := base64.StdEncoding.EncodeToString([]byte(`{"v":2,"port":443,"id":"` + testID + `","add":"example.test","aid":"0","net":"ws","tls":"tls","host":"edge.test:443"}`))
	l, err := parseLine("vmess://" + encoded)
	if err != nil || l.Endpoint.SNI != "edge.test" || !l.Endpoint.TLS || l.Endpoint.Path != "/" {
		t.Fatal("TLS defaults", err)
	}
	for _, raw := range []string{"vmess://not-json", share("bad", "127.0.0.1:0", "tcp"), share("test", "127.0.0.1:80", "grpc"), share("bad\nname", "127.0.0.1:80", "tcp")} {
		if _, err := parseLine(raw); err == nil {
			t.Fatal("invalid link accepted")
		}
	}
	for _, raw := range []string{"http://wrong", "https://me:secret@site.test/", "https://bad.test:99999", "https://site.test/path?q=secret", "https://site.test/#secret"} {
		if validProbeURL(raw) {
			t.Fatal("invalid probe URL accepted")
		}
	}
	var cfg = lineConfig{Selected: "missing"}
	if cfg.validate() == nil {
		t.Fatal("invalid selection would silently use system network")
	}
}

func adminRequest(s *Service, auth bool, action string, payload any) *httptest.ResponseRecorder {
	b, _ := json.Marshal(payload)
	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8765/api/lines/"+action, bytes.NewReader(b))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-RuleRelay", "1")
	if auth {
		req.AddCookie(&http.Cookie{Name: "rr_admin", Value: "testsession"})
	}
	resp := httptest.NewRecorder()
	s.Admin("127.0.0.1:8765", nil).ServeHTTP(resp, req)
	return resp
}

func TestLineAdmin(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "data")
	s, err := Open(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if s != nil {
			s.Close()
		}
	}()
	s.adminSessions["testsession"] = time.Now().Add(time.Hour)
	link := share("Node", "127.0.0.1:25467", "ws")
	payload := map[string]string{"links": link + "\r\n\n" + share("Duplicate", "127.0.0.1:25467", "ws") + "\nvmess://badlink\n" + share(testID, "127.0.0.1:25468", "tcp")}
	if r := adminRequest(s, false, "import", payload); r.Code != 401 {
		t.Fatal(r.Code)
	}
	r := adminRequest(s, true, "import", payload)
	var report importReport
	if json.Unmarshal(r.Body.Bytes(), &report) != nil || report.Added != 2 || report.Duplicates != 1 || len(report.Errors) != 1 || !strings.Contains(report.Errors[0], "第 4 行") || s.policy.exit.line != nil {
		t.Fatal(r.Body.String())
	}
	id := s.st.Lines.Nodes[0].ID
	body := map[string]string{"id": id}
	if r := adminRequest(s, true, "select", body); r.Code != 200 {
		t.Fatal(r.Body.String())
	}
	if r := adminRequest(s, true, "delete", body); r.Code != 400 {
		t.Fatal("active line deleted")
	}
	if r := adminRequest(s, true, "select", map[string]string{}); r.Code != 400 {
		t.Fatal("empty select restored base network")
	}
	if r := adminRequest(s, true, "settings", map[string]any{"auto": true, "probeURL": "https://lab.test/check"}); r.Code != 200 {
		t.Fatal(r.Body.String())
	}
	status, _ := json.Marshal([]any{s.status(), s.invitation(randomHex(32)), s.history})
	s.Close()
	s = nil
	disk, err := os.ReadFile(filepath.Join(dir, "receiver.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	for _, b := range [][]byte{disk, status, r.Body.Bytes()} {
		for _, secret := range []string{testID, "badlink", "vmess://", "edge.test", "privatews", "127.0.0.1:25467"} {
			if bytes.Contains(b, []byte(secret)) {
				t.Fatal("leaked private line data")
			}
		}
	}
	s, err = Open(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	if s.policy.exit.line == nil || s.policy.exit.line.ID != id || !s.st.Lines.Auto || s.st.Lines.ProbeURL != "https://lab.test/check" {
		t.Fatal("selection lost on restart")
	}
	s.adminSessions["testsession"] = time.Now().Add(time.Hour)
	if r := adminRequest(s, true, "restore", nil); r.Code != 200 || s.policy.exit.line != nil {
		t.Fatal("failed to restore")
	}
	if r := adminRequest(s, true, "delete", body); r.Code != 200 || len(s.st.Lines.Nodes) != 1 {
		t.Fatal("remove")
	}
}

// This test node accepts a real VMess stream. It can reach only an in-process
// echo handler or the loopback HTTPS fixture, never the supplied destination.
type testNode struct {
	vmess.Handler
	tag   string
	https string
}

func (n testNode) NewConnection(ctx context.Context, c net.Conn, m M.Metadata) error {
	switch m.Destination.String() {
	case "example.com:443":
		upstream, err := net.DialTimeout("tcp", n.https, time.Second)
		if err != nil {
			return err
		}
		defer upstream.Close()
		wire.Splice(c, upstream)
	case "private.test:8443":
		buf := make([]byte, 1)
		for {
			if _, err := io.ReadFull(c, buf); err != nil {
				return err
			}
			if _, err := c.Write([]byte(n.tag + string(buf))); err != nil {
				return err
			}
		}
	default:
		return fmt.Errorf("unexpected upstream")
	}
	return nil
}

func loopNode(t *testing.T, tag, transport, https string) vmessLine {
	t.Helper()
	v := vmess.NewService[string](testNode{tag: tag, https: https})
	if err := v.UpdateUsers([]string{"test"}, []string{testID}, []int{0}); err != nil {
		t.Fatal(err)
	}
	if err := v.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { v.Close() })
	handle := func(c net.Conn) {
		defer c.Close()
		c.SetDeadline(time.Now().Add(10 * time.Second))
		_ = v.NewConnection(context.Background(), c, M.Metadata{})
	}
	var addr string
	if transport == "ws" {
		h := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/privatews" || r.Host != "edge.test" {
				http.Error(w, "ws headers", 400)
				return
			}
			socket, err := websocket.Accept(w, r, nil)
			if err != nil {
				return
			}
			defer socket.CloseNow()
			handle(websocket.NetConn(context.Background(), socket, websocket.MessageBinary))
		}))
		t.Cleanup(h.Close)
		addr = h.Listener.Addr().String()
	} else {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { ln.Close() })
		addr = ln.Addr().String()
		go func() {
			for {
				c, err := ln.Accept()
				if err != nil {
					return
				}
				go handle(c)
			}
		}()
	}
	l, err := parseLine(share(tag, addr, transport))
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func TestLineMeasurement(t *testing.T) {
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:1")
	h := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/probe" || r.Host != "example.com" {
			http.Error(w, "bad path", 400)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer h.Close()
	roots := x509.NewCertPool()
	roots.AddCert(h.Certificate())
	for _, transport := range []string{"tcp", "ws"} {
		t.Run(transport, func(t *testing.T) {
			l := loopNode(t, "A", transport, h.Listener.Addr().String())
			const address = "https://example.com/probe"
			result := measure(t.Context(), l, address, roots)
			if result.Error != "" || result.Connect < 1 || result.Latency < result.Connect {
				t.Fatalf("probe failed %+v", result)
			}
			if measure(t.Context(), l, address, nil).Error == "" {
				t.Fatal("untrusted certificate accepted")
			}
			l.Endpoint.UUID = "a68e8716-5770-45d0-84e3-5419c5f80938"
			if measure(t.Context(), l, address, roots).Error == "" {
				t.Fatal("wrong credentials accepted")
			}
		})
	}
}

func TestLineSwitchLive(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "data"), "")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	a, b := loopNode(t, "A", "tcp", ""), loopNode(t, "B", "ws", "")
	token := randomHex(32)
	next := s.st
	next.Lines = lineConfig{Nodes: []vmessLine{a, b}, Selected: a.ID}
	next.Peers = []peer{{PeerView: PeerView{ID: 1, Name: "test", Enabled: true, Targets: map[string]string{"lab.test:443": "private.test:8443"}}, Token: token}}
	next.Rules = []wire.Rule{{Host: "lab.test", Port: 443, Action: wire.Relay}}
	if err = s.save(next); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { s.handleData(nil, w, r, nil) }))
	defer server.Close()
	connect := func(host string, code int) net.Conn {
		c, err := net.DialTimeout("tcp", server.Listener.Addr().String(), time.Second)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.Close() })
		c.SetDeadline(time.Now().Add(5 * time.Second))
		fmt.Fprintf(c, "CONNECT %s:443 HTTP/1.1\r\nHost: %s:443\r\nProxy-Authorization: Bearer %s\r\n\r\n", host, host, token)
		resp, err := http.ReadResponse(bufio.NewReader(c), nil)
		if err != nil || resp.StatusCode != code {
			t.Fatal("CONNECT", resp, err)
		}
		return c
	}
	check := func(c net.Conn, tag string) {
		c.Write([]byte("!"))
		b := make([]byte, 2)
		if _, err := io.ReadFull(c, b); err != nil || string(b) != tag+"!" {
			t.Fatal("wrong exit", tag, string(b), err)
		}
	}
	connect("denied.test", 403).Close()
	first := connect("lab.test", 200)
	defer first.Close()
	check(first, "A")
	s.mu.Lock()
	err = s.selectLine(b.ID, "switch")
	s.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	second := connect("lab.test", 200)
	defer second.Close()
	check(second, "B")
	check(first, "A")
}

func TestLineAutoSwitch(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "data"), "")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.data = &http.Server{}
	defer func() { s.data = nil }()
	s.checks.pending = map[string]bool{}
	a, b, c := vmessLine{ID: "a"}, vmessLine{ID: "b"}, vmessLine{ID: "c"}
	cfg := lineConfig{Nodes: []vmessLine{a, b, c}, Selected: a.ID, Auto: true, ProbeURL: defaultProbe}
	next := s.st
	next.Lines = cfg
	if err = s.save(next); err != nil {
		t.Fatal(err)
	}
	var queue []vmessLine
	finish := func(nodes []vmessLine, results ...measurement) bool {
		return s.finishAutoBatch(t.Context(), cfg, nodes, results, &queue)
	}
	ok, fail := measurement{Latency: 45}, measurement{Error: "timeout"}
	if !finish([]vmessLine{a}, ok) || len(queue) != 0 {
		t.Fatal("healthy line should not probe backups")
	}
	if finish([]vmessLine{a}, fail) || len(queue) != 2 {
		t.Fatal("missing backups")
	}
	queue = nil
	if !finish([]vmessLine{b, c}, fail, fail) || s.st.Lines.Selected != a.ID {
		t.Fatal("all failed changed selection")
	}
	if !finish([]vmessLine{b, c}, ok, measurement{Latency: 15}) || s.st.Lines.Selected != c.ID {
		t.Fatal("fastest verified backup not selected")
	}
	if !finish([]vmessLine{b}, ok) || s.st.Lines.Selected != c.ID {
		t.Fatal("stale job changed new selection")
	}
	stored, err := s.db.load()
	if err != nil || stored.Lines.Selected != c.ID {
		t.Fatal("automatic choice not persisted")
	}
}

func TestLineNoFallback(t *testing.T) {
	dst, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer dst.Close()
	bad := vmessLine{Endpoint: lineEndpoint{Address: "127.0.0.1:0", UUID: testID, Cipher: "auto", Transport: "tcp"}}
	for _, proxy := range []string{"", "http://" + dst.Addr().String()} {
		ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
		out := exit{proxy: proxy, line: &bad}
		c, err := out.dial(ctx, dst.Addr().String())
		cancel()
		if err == nil {
			c.Close()
			t.Fatal("unexpected direct dial")
		}
	}
	dst.(*net.TCPListener).SetDeadline(time.Now().Add(100 * time.Millisecond))
	if c, err := dst.Accept(); err == nil {
		c.Close()
		t.Fatal("leaked connection to default exit")
	}
}
