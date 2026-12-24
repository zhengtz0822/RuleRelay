package receiver

import (
	"bytes"
	"context"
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
	"sync/atomic"
	"testing"
	"time"
)

const feedToken = "synthetic-subscription-token"
const testFeedURL = "https://example.com/feed?token=" + feedToken

// Map the public test name to a private HTTPS fixture only for these tests.
// No real subscription, DNS request, proxy or third-party service is involved.
func fixtureClient(t *testing.T, handler http.HandlerFunc) *http.Client {
	t.Helper()
	server := httptest.NewTLSServer(handler)
	t.Cleanup(server.Close)
	c := subscriptionClient()
	tr := c.Transport.(*http.Transport)
	tr.TLSClientConfig.RootCAs = server.Client().Transport.(*http.Transport).TLSClientConfig.RootCAs
	tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		if addr != "example.com:443" {
			return nil, fmt.Errorf("unexpected host")
		}
		return (&net.Dialer{}).DialContext(ctx, network, server.Listener.Addr().String())
	}
	return c
}

func TestSubscriptionSource(t *testing.T) {
	for _, address := range []string{
		"http://example.com/a", "file:///tmp/a", "https://user:secret@example.com",
		"https://127.0.0.1/a", "https://[::ffff:127.0.0.1]/a", "https://[::1]/a",
		"https://localhost/a", "https://10.0.0.1:80", "https://169.254.169.254/",
		"https://example.com:99999/", "https://example.com/#fragment",
	} {
		if validSubscriptionURL(address) {
			t.Fatal("invalid source accepted", address)
		}
	}
	for _, addr := range []string{"192.168.1.1:443", "[fc00::1]:443", "100.64.0.1:443", "[::ffff:10.0.0.1]:443", "[fe80::1]:443", "127.0.0.1:8080", "169.254.169.254:80", "unresolved:443"} {
		if publicSocket(t.Context(), "tcp", addr, nil) == nil {
			t.Fatal("non-public socket allowed", addr)
		}
	}
	if publicSocket(t.Context(), "tcp", "1.1.1.1:443", nil) != nil || !validSubscriptionURL(testFeedURL) {
		t.Fatal("valid public destination blocked")
	}
	for _, transport := range []string{"tcp", "ws"} {
		l, err := parseLine(share("local", "127.0.0.1:1", transport))
		if err != nil {
			t.Fatal(err)
		}
		l.Subscribed = true
		if c, err := l.connect(t.Context()); err == nil || !strings.Contains(err.Error(), "订阅只允许公网地址") {
			if c != nil {
				c.Close()
			}
			t.Fatal("subscription node bypassed address policy", err)
		}
	}
	a := share("test", "a.example.test:443", "tcp")
	b := share("test", "b.example.test:443", "ws")
	raw := a + "\n" + b + "\r\n" + a + "\n# comment\nvless://x\nvmess://wrong\n" + share("bad", "192.168.1.1:443", "tcp")
	encoded := base64.StdEncoding.EncodeToString([]byte(raw))
	for _, body := range []string{raw, "\ufeff" + encoded[:23] + "\r\n" + encoded[23:], base64.RawURLEncoding.EncodeToString([]byte(raw))} {
		result, err := parseSubscription(body)
		if err != nil || len(result.lines) != 2 || result.skipped != 4 || !result.lines[0].Subscribed {
			t.Fatal("invalid parsed content", err, result.skipped)
		}
	}
	for _, body := range []string{"", "invalid", "vless://unsupported", "<html>login</html>"} {
		if _, err := parseSubscription(body); err == nil {
			t.Fatal("invalid response accepted")
		}
	}
	var large strings.Builder
	for i := 0; i <= maxLines; i++ {
		fmt.Fprintln(&large, share("test", fmt.Sprintf("node%d.example.test:443", i), "tcp"))
	}
	if _, err := parseSubscription(large.String()); err == nil {
		t.Fatal("oversize list accepted")
	}
}

func TestSubscriptionHTTP(t *testing.T) {
	var calls atomic.Int32
	client := fixtureClient(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		switch r.URL.Path {
		case "/redirect":
			http.Redirect(w, r, "/private/"+feedToken, 302)
		case "/huge":
			_, _ = io.WriteString(w, strings.Repeat("a", maxFeedBytes+1))
		case "/partial":
			w.WriteHeader(206)
			_, _ = io.WriteString(w, share("a", "a.example.test:80", "tcp"))
		default:
			http.Error(w, feedToken, http.StatusForbidden)
		}
	})
	for i, path := range []string{"redirect", "huge", "partial", "error"} {
		_, err := fetchSubscription(t.Context(), client, "https://example.com/"+path+"?token="+feedToken)
		if err == nil || strings.Contains(err.Error(), feedToken) || calls.Load() != int32(i+1) {
			t.Fatal("response or redirect handling", err)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := fetchSubscription(ctx, client, testFeedURL); err == nil || strings.Contains(err.Error(), feedToken) {
		t.Fatal("cancellation exposed URL")
	}
}

func feedSnapshot(t *testing.T, s *Service) lineConfig {
	t.Helper()
	timeout := time.After(10 * time.Second)
	for {
		s.mu.Lock()
		busy, cfg := len(s.feed.running) != 0, s.st.Lines
		s.mu.Unlock()
		if !busy {
			return cfg
		}
		select {
		case <-timeout:
			t.Fatal("subscription did not complete")
		case <-time.After(5 * time.Millisecond):
		}
	}
}

func TestSubscriptionLifecycle(t *testing.T) {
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
	marker := make(chan struct{})
	unblock := make(chan struct{})
	var calls atomic.Int32
	a, b, c := share("A", "a.example.test:443", "tcp"), share("B", "b.example.test:443", "ws"), share("C", "c.example.test:443", "tcp")
	manual := share("manual", "manual.example.test:443", "tcp")
	var response atomic.Value
	response.Store(a + "\n" + b + "\n" + manual)
	client := fixtureClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("token") != feedToken || r.Method != "GET" {
			http.Error(w, "bad request", 400)
			return
		}
		if calls.Add(1) == 1 {
			close(marker)
			select {
			case <-unblock:
			case <-r.Context().Done():
				return
			}
		}
		_, _ = io.WriteString(w, base64.StdEncoding.EncodeToString([]byte(response.Load().(string))))
	})
	s.feed.client = client
	s.adminSessions["testsession"] = time.Now().Add(time.Hour)
	req := func(path string, body any, code int) {
		t.Helper()
		r := adminRequest(s, true, path, body)
		if r.Code != code || strings.Contains(r.Body.String(), feedToken) {
			t.Fatalf("unexpected %s result %d", path, r.Code)
		}
	}
	if r := adminRequest(s, false, "subscription", map[string]string{"url": testFeedURL}); r.Code != 401 {
		t.Fatal("missing authentication")
	}
	req("subscription", map[string]any{"url": testFeedURL, "hours": -1}, 400)
	req("subscription", map[string]any{"url": testFeedURL}, 200)
	select {
	case <-marker:
	case <-time.After(5 * time.Second):
		t.Fatal("first update not started")
	}
	req("subscription/refresh", nil, 400)
	req("import", map[string]string{"links": manual}, 200)
	close(unblock)
	cfg := feedSnapshot(t, s)
	if len(cfg.Nodes) != 3 || cfg.Nodes[0].Subscribed || cfg.Selected != "" || cfg.Feeds[0].Skipped != 1 || cfg.Feeds[0].Hours != 6 || cfg.Feeds[0].LastSuccess == 0 {
		t.Fatal("initial sync did not merge with manual edits", cfg.Feeds[0].Error)
	}
	activeID := cfg.Nodes[1].ID
	req("select", map[string]string{"id": activeID}, 200)
	req("subscription/delete", nil, 400)
	req("delete", map[string]string{"id": cfg.Nodes[2].ID}, 400)
	s.mu.Lock()
	s.scheduleSubscription(cfg.Feeds[0].next() - 1)
	if len(s.feed.running) != 0 {
		t.Error("scheduled too early")
	}
	s.checks.results[activeID] = measurement{Latency: 35}
	rotated := "96644482-189f-4569-b80b-ff002d477700"
	data, _ := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(a, "vmess://"))
	newA := "vmess://" + base64.RawURLEncoding.EncodeToString(bytes.ReplaceAll(data, []byte(testID), []byte(rotated)))
	response.Store(newA + "\n" + c)
	s.scheduleSubscription(cfg.Feeds[0].next())
	s.mu.Unlock()
	cfg = feedSnapshot(t, s)
	if calls.Load() != 2 || len(cfg.Nodes) != 3 || cfg.Selected != activeID || cfg.Nodes[1].Endpoint.UUID != rotated || cfg.Nodes[1].ID != activeID || cfg.Nodes[2].Name != "C" {
		t.Fatal("scheduled credential rotation failed")
	}
	if s.checks.results[activeID].Latency != 0 {
		t.Fatal("measurement should have expired")
	}
	response.Store("invalid " + feedToken)
	req("subscription/refresh", nil, 200)
	cfg = feedSnapshot(t, s)
	if cfg.Feeds[0].Error == "" || len(cfg.Nodes) != 3 || cfg.Selected != activeID {
		t.Fatal("failed refresh changed current lines")
	}
	response.Store(c)
	req("subscription/refresh", nil, 200)
	cfg = feedSnapshot(t, s)
	if cfg.Feeds[0].Error != "" || !cfg.Nodes[cfg.index(activeID)].Withdrawn || s.policy.exit.line == nil || s.policy.exit.line.ID != activeID {
		t.Fatal("withdrawn active node silently changed exit")
	}
	req("subscription", map[string]any{"hours": 0}, 200)
	s.mu.Lock()
	s.scheduleSubscription(now() + 360000)
	if len(s.feed.running) != 0 {
		t.Error("paused subscription refreshed")
	}
	public, _ := json.Marshal([]any{s.status(), s.history, s.invitation(randomHex(32))})
	s.mu.Unlock()
	if bytes.Contains(public, []byte(feedToken)) || bytes.Contains(public, []byte(rotated)) {
		t.Fatal("public status exposed credentials")
	}
	s.Close()
	s = nil
	disk, err := os.ReadFile(filepath.Join(dir, "receiver.sqlite"))
	if err != nil || bytes.Contains(disk, []byte(feedToken)) {
		t.Fatal("subscription URL not protected")
	}
	s, err = Open(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	s.adminSessions["testsession"] = time.Now().Add(time.Hour)
	cfg = feedSnapshot(t, s)
	if cfg.Feeds[0].URL != testFeedURL || cfg.Feeds[0].Hours != 0 || cfg.Selected != activeID || !cfg.Nodes[cfg.index(activeID)].Withdrawn {
		t.Fatal("configuration did not survive restart")
	}
	req("select", map[string]string{"id": cfg.Nodes[0].ID}, 200)
	if s.st.Lines.index(activeID) >= 0 {
		t.Fatal("withdrawn node retained after switching")
	}
	req("subscription/delete", nil, 200)
	if len(s.st.Lines.Nodes) != 1 || s.st.Lines.Nodes[0].Name != "manual" || len(s.st.Lines.Feeds) != 0 || s.policy.exit.line.ID != cfg.Nodes[0].ID {
		t.Fatal("delete disturbed manual lines")
	}
}
