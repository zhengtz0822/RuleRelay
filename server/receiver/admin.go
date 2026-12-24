package receiver

import (
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"slices"
	"strings"
	"time"

	"rule-relay/internal/defaults"
	"rule-relay/internal/wire"
)

func (s *Service) Admin(addr string, site fs.FS) http.Handler {
	files := http.FileServer(http.FS(site))
	_, port, _ := net.SplitHostPort(addr)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; object-src 'none'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
		w.Header().Set("Cache-Control", "no-store")
		origin := r.Header.Get("Origin")
		if (r.Host != addr && r.Host != "localhost:"+port) || (origin != "" && origin != "http://"+r.Host) {
			http.Error(w, "invalid host", 403)
			return
		}
		if !strings.HasPrefix(r.URL.Path, "/api/") {
			if r.URL.Path != "/" && !strings.HasPrefix(r.URL.Path, "/assets/") {
				http.NotFound(w, r)
				return
			}
			files.ServeHTTP(w, r)
			return
		}
		if r.Header.Get("X-RuleRelay") != "1" || (r.Method != "GET" && r.Method != "POST") {
			http.Error(w, "invalid request", 403)
			return
		}
		if r.Method == "POST" {
			if !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
				http.Error(w, "JSON required", 415)
				return
			}
			http.NewResponseController(w).SetReadDeadline(time.Now().Add(8 * time.Second))
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		path := r.URL.Path
		if path == "/api/session" && r.Method == "GET" {
			respond(w, map[string]bool{"setup": len(s.st.Admin) == 0, "loggedIn": s.authorized(r)})
			return
		}
		if !s.authorized(r) && (path != "/api/login" || r.Method != "POST") {
			http.Error(w, "登录已失效", 401)
			return
		}
		if r.Method == "GET" {
			switch path {
			case "/api/status":
				respond(w, s.status())
			case "/api/events":
				respond(w, s.history)
			case "/api/rules":
				respond(w, wire.Snapshot{Version: s.policy.version, Rules: s.st.Rules})
			case "/api/defaults":
				respond(w, defaults.Rules())
			default:
				http.NotFound(w, r)
			}
			return
		}
		var err error
		switch path {
		case "/api/login", "/api/password":
			err = s.adminLogin(w, r, path == "/api/password")
		case "/api/lines/subscription", "/api/lines/subscription/refresh", "/api/lines/subscription/delete":
			err = s.manageSubscription(w, r, strings.TrimPrefix(path, "/api/lines/subscription"))
		case "/api/lines/import":
			var req struct{ Links string }
			if err = decode(w, r, &req, 1<<20); err == nil {
				var report importReport
				if report, err = s.importLines(req.Links); err == nil {
					respond(w, report)
					return
				}
			}
		case "/api/lines/select", "/api/lines/restore", "/api/lines/delete", "/api/lines/test", "/api/lines/settings":
			err = s.manageLine(w, r, strings.TrimPrefix(path, "/api/lines/"))
		case "/api/logout":
			if cookie, e := r.Cookie("rr_admin"); e == nil {
				delete(s.adminSessions, cookie.Value)
			}
			http.SetCookie(w, &http.Cookie{Name: "rr_admin", Path: "/api/", MaxAge: -1, HttpOnly: true, SameSite: http.SameSiteStrictMode})
		case "/api/groups", "/api/routing":
			err = s.manageRoutes(w, r, path == "/api/groups")
		case "/api/peer":
			var req peerRequest
			if err = decode(w, r, &req, 1<<20); err == nil {
				err = s.editPeer(req)
			}
		case "/api/invite":
			var req struct{ ID int }
			if err = decode(w, r, &req, 1024); err == nil {
				idx := slices.IndexFunc(s.st.Peers, func(p peer) bool { return p.ID == req.ID && p.Enabled })
				if idx < 0 || !s.policy.usable() {
					err = errors.New("参与者已停用或证书已失效")
				} else {
					s.emit("admin", s.st.Peers[idx].Name, "生成兼容邀请")
					respond(w, s.invitation(s.st.Peers[idx].Token))
					return
				}
			}
		case "/api/rules":
			var req wire.Snapshot
			if err = decode(w, r, &req, wire.MaxRulesSize); err == nil {
				if req.Version != s.policy.version {
					err = errors.New("规则已被修改，请重新载入后再发布")
				} else {
					next := s.st
					next.Rules = req.Rules
					if err = s.save(next); err == nil {
						s.emit("rules", "", fmt.Sprintf("发布 %d 条规则 · %s", len(req.Rules), s.policy.version[:10]))
					}
				}
			}
		case "/api/network":
			var req struct {
				Network
				Certificate, Key string
				Renew            bool
			}
			if err = decode(w, r, &req, 128<<10); err == nil {
				next := s.st
				next.Net = req.Network
				if s.data != nil {
					err = errors.New("修改网络设置前请先停止接收")
				} else if err = next.Net.validate(); err == nil {
					switch {
					case req.Certificate != "" || req.Key != "":
						next.Certificate = req.Certificate
						next.Key = req.Key
						next.Custom = true
					case req.Renew || next.Net.host() != s.st.Net.host():
						err = next.issue()
					}
					if err == nil {
						err = s.save(next)
					}
					if err == nil {
						s.fault = ""
						s.emit("admin", "", "已保存网络设置")
					}
				}
			}
		case "/api/run":
			var req struct{ Running bool }
			if err = decode(w, r, &req, 1024); err == nil {
				next := s.st
				next.Running = req.Running
				if req.Running {
					was := s.data != nil
					if err = s.start(); err != nil {
						s.fault = err.Error()
					} else if err = s.save(next); err != nil && !was {
						s.halt()
					}
				} else if err = s.save(next); err == nil {
					s.halt()
					s.fault = ""
				}
			}
		default:
			http.NotFound(w, r)
			return
		}
		if err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		respond(w, map[string]bool{"ok": true})
	})
}
func (s *Service) status() map[string]any {
	peers := []PeerView{}
	devices := []PresenceEvent{}
	for _, p := range s.st.Peers {
		peers = append(peers, p.PeerView)
	}
	for _, e := range s.devices {
		devices = append(devices, e)
	}
	slices.SortFunc(devices, func(a, b PresenceEvent) int { return int(b.LastSeen - a.LastSeen) })
	return map[string]any{
		"lines":  s.lineStatus(),
		"groups": s.st.Groups, "routing": s.routingStatus(),
		"running": s.data != nil, "fault": s.fault, "network": s.st.Net, "entrance": s.st.Net.entrance(), "lan": lanIP(),
		"fingerprint": s.policy.fingerprint, "expires": s.policy.pair.Leaf.NotAfter.Unix(), "custom": s.st.Custom,
		"started": s.started, "now": now(), "peers": peers, "devices": devices, "version": s.policy.version, "ruleCount": len(s.st.Rules),
		"active": len(s.streams), "opened": s.opened.Load(), "failed": s.failed.Load(), "up": s.up.Load(), "down": s.down.Load(),
	}
}
