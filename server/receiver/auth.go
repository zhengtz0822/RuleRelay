package receiver

import (
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"golang.org/x/crypto/bcrypt"
)

type window struct {
	start time.Time
	n     int
}
type limiter struct {
	mu       sync.Mutex
	attempts map[string]window
}

func (l *limiter) allow(key string, maximum int) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.attempts == nil {
		l.attempts = map[string]window{}
	}
	if len(l.attempts) > 2048 {
		for k, v := range l.attempts {
			if time.Since(v.start) > time.Minute {
				delete(l.attempts, k)
			}
		}
		if len(l.attempts) > 2048 {
			return false
		}
	}
	v := l.attempts[key]
	if time.Since(v.start) > time.Minute {
		v = window{start: time.Now()}
	}
	v.n++
	l.attempts[key] = v
	return v.n <= maximum
}
func hashPassword(pass string) ([]byte, error) {
	if utf8.RuneCountInString(pass) < 10 || len(pass) > 72 || strings.TrimSpace(pass) == "" {
		return nil, errors.New("密码至少 10 个字符，最多 72 字节")
	}
	return bcrypt.GenerateFromPassword([]byte(pass), bcrypt.DefaultCost)
}

var dummy, _ = bcrypt.GenerateFromPassword([]byte(randomHex(20)), bcrypt.DefaultCost)

func (s *Service) deviceLogin(srv *http.Server, w http.ResponseWriter, r *http.Request) {
	http.NewResponseController(w).SetReadDeadline(time.Now().Add(5 * time.Second))
	var input struct{ Username, Password string }
	ip, _, _ := net.SplitHostPort(r.RemoteAddr)
	if decode(w, r, &input, 2048) != nil || input.Username == "" {
		http.Error(w, "invalid login", 400)
		return
	}
	name := strings.ToLower(strings.TrimSpace(input.Username))
	if name == "" || len(name) > 256 || len(input.Password) > 72 {
		http.Error(w, "invalid login", 401)
		return
	}
	select {
	case s.logins <- struct{}{}:
		defer func() { <-s.logins }()
	default:
		http.Error(w, "retry later", 429)
		return
	}
	if !s.limiter.allow("ip:"+ip, 60) || !s.limiter.allow("user:"+name, 10) {
		http.Error(w, "retry later", 429)
		return
	}
	s.mu.Lock()
	idx := slices.IndexFunc(s.st.Peers, func(p peer) bool { return p.Enabled && p.Username != "" && strings.EqualFold(p.Username, name) })
	hash := dummy
	var id int
	if idx >= 0 {
		hash = s.st.Peers[idx].Password
		id = s.st.Peers[idx].ID
	}
	s.mu.Unlock()
	valid := bcrypt.CompareHashAndPassword(hash, []byte(input.Password)) == nil
	s.mu.Lock()
	defer s.mu.Unlock()
	if !valid || idx < 0 || s.data != srv || idx >= len(s.st.Peers) || s.st.Peers[idx].ID != id || !s.st.Peers[idx].Enabled || !slices.Equal(s.st.Peers[idx].Password, hash) || !strings.EqualFold(s.st.Peers[idx].Username, name) {
		http.Error(w, "invalid login", 401)
		return
	}
	next := s.st
	next.Peers = slices.Clone(next.Peers)
	p := &next.Peers[idx]
	token := randomHex(32)
	p.Devices = append(slices.Clone(p.Devices), sha256.Sum256([]byte(token)))
	if len(p.Devices) > 16 {
		p.Devices = p.Devices[len(p.Devices)-16:]
	}
	if s.save(next) != nil {
		http.Error(w, "save failed", 500)
		return
	}
	s.emit("login", p.Name, ip+" · 账号登录")
	respond(w, map[string]any{"token": token, "rules": s.st.Rules, "version": s.policy.version})
}

type loginRequest struct{ Password, Code, NewPassword string }

func (s *Service) authorized(r *http.Request) bool {
	cookie, err := r.Cookie("rr_admin")
	return err == nil && time.Now().Before(s.adminSessions[cookie.Value])
}
func (s *Service) adminLogin(w http.ResponseWriter, r *http.Request, change bool) error {
	var req loginRequest
	if err := decode(w, r, &req, 2048); err != nil {
		return err
	}
	if !s.limiter.allow("admin", 10) {
		return errors.New("尝试次数过多，请稍后再试")
	}
	if len(s.st.Admin) == 0 {
		if s.setupCode == "" || subtle.ConstantTimeCompare([]byte(req.Code), []byte(s.setupCode)) != 1 {
			return errors.New("初始化码不正确，请读取数据目录中的 setup.txt")
		}
		req.NewPassword = req.Password
	} else if bcrypt.CompareHashAndPassword(s.st.Admin, []byte(req.Password)) != nil {
		return errors.New("管理员密码不正确")
	}
	if len(s.st.Admin) == 0 || change {
		next := s.st
		hash, err := hashPassword(req.NewPassword)
		if err != nil {
			return err
		}
		next.Admin = hash
		if err = s.save(next); err != nil {
			return err
		}
		s.setupCode = ""
		os.Remove(filepath.Join(s.db.dir, "setup.txt"))
		clear(s.adminSessions)
		s.emit("admin", "", "已更新管理员密码")
	}
	for k, t := range s.adminSessions {
		if time.Now().After(t) {
			delete(s.adminSessions, k)
		}
	}
	key := randomHex(32)
	s.adminSessions[key] = time.Now().Add(12 * time.Hour)
	http.SetCookie(w, &http.Cookie{Name: "rr_admin", Value: key, Path: "/api/", HttpOnly: true, SameSite: http.SameSiteStrictMode, MaxAge: 43200})
	s.emit("admin", "", "管理员登录")
	return nil
}

func (s *Service) editPeer(req peerRequest) error {
	next := s.st
	next.Peers = slices.Clone(next.Peers)
	i := slices.IndexFunc(next.Peers, func(p peer) bool { return p.ID == req.ID })
	if req.ID != 0 && i < 0 {
		return errors.New("参与者不存在")
	}
	if req.ID == 0 {
		if req.Op != "save" {
			return errors.New("请指定参与者")
		}
		next.NextID++
		req.ID = next.NextID
		i = len(next.Peers)
		next.Peers = append(next.Peers, peer{Token: randomHex(32)})
	}
	p := &next.Peers[i]
	name := p.Name
	text := ""
	revoke := false
	switch req.Op {
	case "remove":
		next.Peers = slices.Delete(next.Peers, i, i+1)
		text = "移除参与者"
		revoke = true
	case "rotate":
		p.Token = randomHex(32)
		p.Devices = nil
		text = "更新令牌并撤销设备"
		revoke = true
	case "save":
		req.Name = strings.TrimSpace(req.Name)
		req.Username = strings.TrimSpace(req.Username)
		if req.Username != p.Username || req.Password != "" {
			p.Devices = nil
			revoke = true
			if req.Username == "" {
				p.Password = nil
			} else {
				b, err := hashPassword(req.Password)
				if err != nil {
					return err
				}
				p.Password = b
			}
		}
		if req.Token != "" {
			p.Token = req.Token
		}
		if req.Targets == nil {
			req.Targets = map[string]string{}
		}
		p.PeerView = req.PeerView
		name = p.Name
		text = "保存参与者设置"
	default:
		return errors.New("未知操作")
	}
	if err := s.save(next); err != nil {
		return err
	}
	if revoke {
		for k, v := range s.devices {
			if v.ParticipantID == req.ID {
				delete(s.devices, k)
			}
		}
	}
	s.emit("admin", name, text)
	return nil
}

type peerRequest struct {
	PeerView
	Op       string `json:"op"`
	Password string `json:"password"`
	Token    string `json:"token"`
}
