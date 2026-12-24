package receiver

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"rule-relay/internal/wire"
)

type Service struct {
	feed                     subscriptionWorker
	checks                   lineChecks
	logins                   chan struct{}
	mu                       sync.Mutex
	db                       *store
	st                       state
	policy                   policy
	data                     *http.Server
	fault                    string
	started                  int64
	adminSessions            map[string]time.Time
	setupCode                string
	limiter                  limiter
	slots                    chan struct{}
	devices                  map[string]PresenceEvent
	streams                  map[*stream]bool
	up, down, opened, failed atomic.Int64
	history                  []event
	pending                  chan event
	stop                     chan struct{}
	done                     chan struct{}
}

func Open(dir, legacy string) (*Service, error) {
	db, err := openStore(dir)
	if err != nil {
		return nil, err
	}
	s := &Service{logins: make(chan struct{}, 4), db: db, slots: make(chan struct{}, 128), devices: map[string]PresenceEvent{}, streams: map[*stream]bool{}, adminSessions: map[string]time.Time{}, pending: make(chan event, 1024), stop: make(chan struct{}), done: make(chan struct{})}
	ok := false
	defer func() {
		if !ok {
			db.db.Close()
		}
	}()
	st, err := db.load()
	fresh := errors.Is(err, sql.ErrNoRows)
	if fresh {
		st = initial()
		if legacy != "" {
			if err = st.migrate(legacy); err != nil {
				return nil, err
			}
		}
		if st.Certificate == "" {
			if err = st.issue(); err != nil {
				return nil, err
			}
		}
	} else if err != nil {
		return nil, err
	} else if legacy != "" {
		return nil, errors.New("仅允许迁移到未初始化的接收端")
	}
	migrating := st.Lines.Subscription.URL != ""
	if s.policy, err = st.compile(); err != nil {
		return nil, err
	}
	if fresh || migrating {
		if err = db.save(st); err != nil {
			return nil, err
		}
	}
	s.st = st
	if len(st.Admin) == 0 {
		s.setupCode = randomHex(12)
		path := filepath.Join(dir, "setup.txt")
		if err = os.WriteFile(path, []byte(s.setupCode), 0600); err != nil {
			return nil, err
		}
		log.Printf("首次登录请读取初始化码文件 %s", path)
	}
	if s.history, err = db.recent(); err != nil {
		return nil, err
	}
	go s.writeEvents()
	s.startChecks()
	s.mu.Lock()
	s.scheduleSubscription(now())
	s.mu.Unlock()
	if st.Running {
		s.mu.Lock()
		if err = s.start(); err != nil {
			s.fault = err.Error()
			s.emit("error", "", s.fault)
		}
		s.mu.Unlock()
	}
	ok = true
	return s, nil
}
func (s *Service) Close() {
	s.mu.Lock()
	s.checks.cancel()
	s.halt()
	close(s.stop)
	s.mu.Unlock()
	s.checks.work.Wait()
	<-s.done
	s.db.db.Close()
}
func (s *Service) writeEvents() {
	defer close(s.done)
	store := func(e event) {
		if err := s.db.record(e); err != nil {
			log.Printf("活动记录写入失败 %v", err)
		}
	}
	for {
		select {
		case e := <-s.pending:
			store(e)
		case <-s.stop:
			for {
				select {
				case e := <-s.pending:
					store(e)
				default:
					return
				}
			}
		}
	}
}

// State, event history and listener lifecycle are serialized by mu.
func (s *Service) emit(kind, name, detail string) {
	s.appendEvent(event{At: now(), Kind: kind, Peer: name, Detail: detail})
}
func (s *Service) appendEvent(e event) {
	if len(s.history) >= 300 {
		s.history = s.history[:299]
	}
	s.history = append(s.history, event{})
	copy(s.history[1:], s.history)
	s.history[0] = e
	select {
	case s.pending <- e:
	default:
		log.Print("活动记录队列已满")
	}
}
func (s *Service) save(next state) error {
	// Policy validation normalizes the new copy, never a slice used by live readers.
	next.Rules = slices.Clone(next.Rules)
	next.pruneWithdrawn()
	p, err := next.compile()
	if err != nil {
		return err
	}
	if err = s.db.save(next); err != nil {
		return err
	}
	for id := range s.checks.results {
		if next.Lines.index(id) < 0 {
			delete(s.checks.results, id)
		}
	}
	s.st = next
	s.policy = p
	for c := range s.streams {
		a, ok := p.accounts[c.auth]
		dest, allowed := a.Upstream(c.destination)
		if !ok || !allowed || dest != c.upstream {
			c.cancel()
		}
	}
	for key, e := range s.devices {
		if !slices.ContainsFunc(next.Peers, func(x peer) bool { return x.ID == e.ParticipantID && x.Enabled }) {
			delete(s.devices, key)
		}
	}
	return nil
}
func (s *Service) start() error {
	if s.data != nil {
		return nil
	}
	if !s.policy.usable() {
		return errors.New("证书未生效或已过期，请在网络设置重新签发")
	}
	ln, err := net.Listen("tcp", s.st.Net.Listen)
	if err != nil {
		return fmt.Errorf("无法监听 %s，请检查端口占用。%w", s.st.Net.Listen, err)
	}
	srv := wire.HTTPServer(s.st.Net.Listen, nil)
	srv.WriteTimeout = 15 * time.Second
	srv.TLSConfig.Certificates = append(srv.TLSConfig.Certificates, s.policy.pair)
	presence := PresenceHandler(func(e PresenceEvent) {
		if v, err := hex.DecodeString(e.Version); err != nil || len(v) != 32 {
			e.Version = ""
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.data != srv || !slices.ContainsFunc(s.st.Peers, func(p peer) bool { return p.ID == e.ParticipantID && p.Enabled }) {
			return
		}
		k := fmt.Sprintf("%d/%s", e.ParticipantID, e.Session)
		if _, ok := s.devices[k]; !ok && len(s.devices) >= 400 {
			var oldest string
			for id, d := range s.devices {
				if oldest == "" || d.LastSeen < s.devices[oldest].LastSeen {
					oldest = id
				}
			}
			delete(s.devices, oldest)
		}
		s.devices[k] = e
	})
	srv.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { s.handleData(srv, w, r, presence) })
	s.data = srv
	s.fault = ""
	s.started = now()
	s.emit("system", "", "已启动接收服务 · "+s.st.Net.Listen)
	go func() {
		if err := srv.ServeTLS(ln, "", ""); err != nil && !errors.Is(err, http.ErrServerClosed) {
			s.mu.Lock()
			defer s.mu.Unlock()
			if s.data == srv {
				s.fault = err.Error()
				s.halt()
				s.emit("error", "", s.fault)
			}
		}
	}()
	return nil
}
func (s *Service) halt() {
	if s.data == nil {
		return
	}
	s.stopAutoCheck()
	s.data.Close()
	for c := range s.streams {
		c.cancel()
	}
	s.data = nil
	s.started = 0
	clear(s.devices)
	s.emit("system", "", "已停止接收服务")
}

func (s *Service) handleData(srv *http.Server, w http.ResponseWriter, r *http.Request, presence func(http.ResponseWriter, *http.Request, Access)) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method == "GET" && r.RequestURI == "/v1/identity" {
		s.mu.Lock()
		name := s.st.Net.host()
		s.mu.Unlock()
		respond(w, map[string]string{"serverName": name})
		return
	}
	if r.Method == "POST" && r.RequestURI == "/v1/login" {
		s.deviceLogin(srv, w, r)
		return
	}
	h := r.Header.Values("Proxy-Authorization")
	if len(h) != 1 || len(h[0]) != 71 || !strings.HasPrefix(h[0], "Bearer ") {
		RequestToken(w)
		return
	}
	hash := sha256.Sum256([]byte(h[0][7:]))
	s.mu.Lock()
	a, ok := s.policy.accounts[hash]
	if !ok || s.data != srv {
		s.mu.Unlock()
		RequestToken(w)
		return
	}
	if r.Method == "GET" && r.RequestURI == wire.RulesPath {
		version := s.policy.version
		s.mu.Unlock()
		tag := `"` + version + `"`
		w.Header().Set("ETag", tag)
		if r.Header.Get("If-None-Match") == tag {
			w.WriteHeader(304)
			return
		}
		respond(w, wire.Snapshot{Version: version, Rules: a.Rules})
		return
	}
	if r.Method == "POST" && r.RequestURI == wire.PresencePath {
		s.mu.Unlock()
		presence(w, r, a)
		return
	}
	if r.Method != "CONNECT" {
		s.mu.Unlock()
		http.NotFound(w, r)
		return
	}
	dest, err := wire.ConnectTarget(r)
	if err != nil {
		s.mu.Unlock()
		http.Error(w, "invalid target", 400)
		return
	}
	upstream, ok := a.Upstream(dest)
	if !ok {
		s.failed.Add(1)
		s.emit("denied", a.Name, dest.String())
		s.mu.Unlock()
		http.Error(w, "not allowed", 403)
		return
	}
	select {
	case s.slots <- struct{}{}:
		defer func() { <-s.slots }()
	default:
		s.mu.Unlock()
		http.Error(w, "busy", 503)
		return
	}
	ctx, cancel := context.WithCancel(r.Context())
	route, found := s.policy.routes[a.ID]
	if !found {
		cancel()
		s.mu.Unlock()
		http.Error(w, "no route", http.StatusServiceUnavailable)
		return
	}
	c := &stream{cancel: cancel, auth: hash, destination: dest, upstream: upstream, service: s, peerID: a.ID, exitName: route.label}
	s.streams[c] = true
	out := route.out
	s.mu.Unlock()
	detail := dest.String()
	if dest != upstream {
		detail += " → " + upstream.String()
	}
	detail += " · " + route.origin + " · " + route.label
	wire.ServeTunnel(w, r.WithContext(ctx), upstream, func(ctx context.Context, t target) (net.Conn, error) {
		conn, err := out.dial(ctx, t.String())
		s.mu.Lock()
		defer s.mu.Unlock()
		if err != nil {
			s.failed.Add(1)
			s.emit("failed", a.Name, detail+" · "+err.Error())
			return nil, err
		}
		if ctx.Err() != nil {
			conn.Close()
			return nil, ctx.Err()
		}
		c.Conn = conn
		s.opened.Add(1)
		s.emit("opened", a.Name, detail)
		return c, nil
	})
	cancel()
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.streams, c)
	if c.Conn != nil {
		s.appendEvent(event{now(), "closed", a.Name, detail, c.up, c.down})
	}
}

func respond(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	json.NewEncoder(w).Encode(v)
}
func decode(w http.ResponseWriter, r *http.Request, v any, limit int64) error {
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit))
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil || d.Decode(new(any)) != io.EOF {
		return errors.New("请求格式不正确或内容过大")
	}
	return nil
}
