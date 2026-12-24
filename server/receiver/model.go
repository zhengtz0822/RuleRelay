package receiver

import (
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"slices"
	"strings"
	"time"

	"rule-relay/internal/defaults"
	"rule-relay/internal/wire"
)

type Network struct {
	Listen  string `json:"listen"`
	Address string `json:"address"`
	Forward string `json:"forward"`
	Proxy   string `json:"proxy"`
}

func (n Network) entrance() string {
	if n.Forward != "" {
		return n.Forward
	}
	return n.Address
}
func (n Network) host() string { h, _, _ := net.SplitHostPort(n.Address); return h }
func lanIP() string {
	interfaces, _ := net.Interfaces()
	var best string
	score := 0
	for _, it := range interfaces {
		if it.Flags&net.FlagUp == 0 || it.Flags&(net.FlagLoopback|net.FlagPointToPoint) != 0 {
			continue
		}
		name := strings.ToLower(it.Name)
		if slices.ContainsFunc([]string{"tun", "tap-", "vpn", "wireguard", "docker", "vethernet", "virtual", "vmnet", "bridge", "wsl", "veth"}, func(x string) bool { return strings.Contains(name, x) }) {
			continue
		}
		all, _ := it.Addrs()
		for _, a := range all {
			p, err := netip.ParsePrefix(a.String())
			ip := p.Addr().Unmap()
			if err != nil || !ip.Is4() || !ip.IsGlobalUnicast() || netip.MustParsePrefix("198.18.0.0/15").Contains(ip) {
				continue
			}
			rank := 1
			if ip.IsPrivate() {
				rank++
			}
			if len(it.HardwareAddr) > 0 {
				rank++
			}
			if rank > score {
				best = ip.String()
				score = rank
			}
		}
	}
	return best
}
func (n *Network) validate() error {
	listen, err := wire.ParseTarget(strings.TrimSpace(n.Listen))
	if err != nil {
		return errors.New("监听地址应填写 IP 和端口")
	}
	addr, err := netip.ParseAddr(listen.Host)
	if err != nil {
		return errors.New("监听地址必须是本机 IP")
	}
	n.Listen = listen.String()
	if n.Address == "" {
		if addr.IsUnspecified() {
			listen.Host = lanIP()
			if listen.Host == "" {
				return errors.New("请指定可达的对外地址")
			}
		}
		n.Address = listen.String()
	}
	for _, v := range []*string{&n.Address, &n.Forward} {
		if *v == "" {
			continue
		}
		endpoint, e := wire.ParseTarget(strings.TrimSpace(*v))
		ip, _ := netip.ParseAddr(endpoint.Host)
		if e != nil || ip.IsUnspecified() {
			return errors.New("请填写有效的对外地址或中转入口，格式为 主机:端口")
		}
		*v = endpoint.String()
	}
	return validateProxy(n.Proxy)
}

type PeerView struct {
	ID       int               `json:"id"`
	Name     string            `json:"name"`
	Username string            `json:"username"`
	Enabled  bool              `json:"enabled"`
	Targets  map[string]string `json:"targets"`
}
type peer struct {
	PeerView
	GroupID  string
	Plan     routePlan
	Token    string
	Password []byte
	Devices  [][32]byte
}
type state struct {
	Groups      []routeGroup
	Lines       lineConfig
	Admin       []byte
	Net         Network
	Running     bool
	Rules       []wire.Rule
	NextID      int
	Peers       []peer
	Certificate string
	Key         string
	Custom      bool
}
type policy struct {
	routes      map[int]resolvedRoute
	exit        exit
	accounts    map[[32]byte]Access
	pair        tls.Certificate
	version     string
	fingerprint string
}

func initial() state {
	n := Network{Listen: "0.0.0.0:9443"}
	if n.validate() != nil {
		n.Address = "localhost:9443"
	}
	return state{Net: n, Rules: defaults.Rules(), Peers: []peer{}}
}

func (st *state) issue() error {
	cert, key, err := newPair(st.Net.host())
	if err != nil {
		return err
	}
	st.Certificate = string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert}))
	st.Key = string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: key}))
	st.Custom = false
	return nil
}
func (st *state) compile() (policy, error) {
	var p policy
	if err := st.Lines.validate(); err != nil {
		return p, err
	}
	p.exit.proxy = st.Net.Proxy
	if st.Lines.Selected != "" {
		line := st.Lines.Nodes[st.Lines.index(st.Lines.Selected)]
		p.exit.line = &line
	}
	if err := st.compileRoutes(&p); err != nil {
		return p, err
	}
	if err := st.Net.validate(); err != nil {
		return p, err
	}
	if err := wire.Validate(st.Rules); err != nil {
		return p, err
	}
	p.version = wire.Version(st.Rules)
	pair, err := tls.X509KeyPair([]byte(st.Certificate), []byte(st.Key))
	if err != nil {
		return p, errors.New("PEM 证书和私钥不匹配")
	}
	leaf, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil {
		return p, err
	}
	if err = leaf.VerifyHostname(st.Net.host()); err != nil {
		return p, errors.New("证书不包含指定的对外主机")
	}
	pair.Leaf = leaf
	p.pair = pair
	p.fingerprint = fmt.Sprintf("%X", sha256.Sum256(leaf.Raw))
	p.accounts = make(map[[32]byte]Access)
	names := map[string]bool{}
	for _, user := range st.Peers {
		if strings.TrimSpace(user.Name) == "" || !wire.ValidText(user.Name, 64) {
			return p, errors.New("参与者名称应为 1 到 64 个字符")
		}
		if user.Username != "" {
			name := strings.ToLower(user.Username)
			if !wire.ValidText(name, 64) || names[name] || len(user.Password) == 0 {
				return p, errors.New("账号重复、过长或尚未设置密码")
			}
			names[name] = true
		}
		if b, e := hex.DecodeString(user.Token); e != nil || len(b) != 32 {
			return p, errors.New("令牌须为 64 位十六进制字符")
		}
		a := Access{ID: user.ID, Name: user.Name, Rules: st.Rules, Targets: map[target]target{}}
		for from, to := range user.Targets {
			f, e := wire.ParseTarget(from)
			if e != nil {
				return p, e
			}
			t, e := wire.ParseTarget(to)
			if e != nil {
				return p, e
			}
			if _, ok := a.Targets[f]; ok {
				return p, errors.New("映射的请求地址重复")
			}
			a.Targets[f] = t
		}
		for _, hash := range append(slices.Clone(user.Devices), sha256.Sum256([]byte(user.Token))) {
			if _, ok := p.accounts[hash]; ok {
				return p, errors.New("参与者需要独立凭证")
			}
			p.accounts[hash] = a
		}
	}
	for _, u := range st.Peers {
		if !u.Enabled {
			delete(p.accounts, sha256.Sum256([]byte(u.Token)))
			for _, h := range u.Devices {
				delete(p.accounts, h)
			}
		}
	}
	return p, nil
}
func (p policy) usable() bool {
	leaf := p.pair.Leaf
	return time.Now().After(leaf.NotBefore) && time.Now().Before(leaf.NotAfter)
}
func (s *Service) publicCert() string {
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: s.policy.pair.Leaf.Raw}))
}
func (s *Service) invitation(token string) map[string]any {
	rules := s.st.Rules
	base := defaults.Rules()
	file := map[string]any{"address": s.st.Net.entrance(), "tlsServerName": s.st.Net.host(), "token": token, "certificate": s.publicCert(), "version": 2, "rules": rules}
	payload := map[string]any{}
	for k, v := range file {
		payload[k] = v
	}
	if len(rules) >= len(base) && slices.Equal(rules[:len(base)], base) && !slices.ContainsFunc(rules[len(base):], func(r wire.Rule) bool { return r.Action != wire.Relay }) {
		file["version"] = 1
		payload["version"] = 1
		delete(payload, "rules")
		if len(rules) > len(base) {
			payload["additionalRules"] = rules[len(base):]
		}
	}
	payload["rulesSha256"] = s.policy.version
	b, _ := json.Marshal(payload)
	link := "rulerelay://invite/" + base64.RawURLEncoding.EncodeToString(b)
	if len(link) > 65536 {
		link = ""
	}
	return map[string]any{"link": link, "file": file}
}
