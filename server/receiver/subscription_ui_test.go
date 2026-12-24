package receiver

import (
	"context"
	"encoding/base64"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// Optional browser test. Keep the fixture transport out of the receiver binary.
func TestSubscriptionBrowser(t *testing.T) {
	if os.Getenv("RULERELAY_SUBSCRIPTION_UI") != "1" {
		t.Skip("requires a built web console and Chrome")
	}
	s, err := Open(filepath.Join(t.TempDir(), "data"), "")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var calls atomic.Int32
	s.feed.client = fixtureClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("token") != feedToken {
			http.Error(w, "bad token", 403)
			return
		}
		nodes := []string{
			share("研发专网 · 主线", "edge-a.example.test:443", "ws"),
			share("研发专网 · 备用", "edge-b.example.test:443", "tcp"),
			share("测试环境", "edge-c.example.test:443", "tcp"),
		}
		if r.URL.Path == "/lab" {
			nodes = []string{share("实验室入口", "lab.example.test:443", "ws"), share("实验室备用", "lab-2.example.test:443", "tcp")}
		} else {
			switch calls.Add(1) {
			case 2:
				http.Error(w, "test failure", 503)
				return
			case 3:
				nodes = nodes[1:]
			}
		}
		_, _ = io.WriteString(w, base64.StdEncoding.EncodeToString([]byte(strings.Join(nodes, "\n"))))
	})
	server := httptest.NewUnstartedServer(nil)
	server.Config.Handler = s.Admin(server.Listener.Addr().String(), os.DirFS("../web/publicbuild/site"))
	server.Start()
	defer server.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 140*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "node", "../web/tests/subscription.mjs", server.URL)
	cmd.Env = append(os.Environ(), "RR_TEST_SETUP="+s.setupCode, "RR_TEST_FEED="+testFeedURL)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("UI failed: %v\n%s", err, out)
	}
	if calls.Load() != 3 {
		t.Fatalf("expected three downloads, got %d", calls.Load())
	}
}
