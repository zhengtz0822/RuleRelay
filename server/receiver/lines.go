package receiver

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/gofrs/uuid/v5"
	"rule-relay/internal/wire"
)

const (
	maxLines      = 200
	maxTotalLines = 1000
	defaultProbe  = "https://www.gstatic.com/generate_204"
)

// Stored only inside the encrypted settings blob. Never marshal a line into
// admin responses, invitations, logs or rule snapshots.
type lineEndpoint struct {
	Address, UUID, Cipher      string
	AlterID                    int
	Transport, Host, Path, SNI string
	TLS                        bool
}
type vmessLine struct {
	ID, Name   string
	Endpoint   lineEndpoint
	Subscribed bool
	Source     string
	Withdrawn  bool
}
type lineConfig struct {
	Subscription subscription // migrating from 2.2
	Feeds        []subscription
	Nodes        []vmessLine
	Selected     string
	ProbeURL     string
	Auto         bool
}

func (c lineConfig) index(id string) int {
	return slices.IndexFunc(c.Nodes, func(l vmessLine) bool { return l.ID == id })
}
func (c *lineConfig) validate() error {
	if err := c.validateFeeds(); err != nil {
		return err
	}
	if c.ProbeURL == "" {
		c.ProbeURL = defaultProbe
	}
	if !validProbeURL(c.ProbeURL) {
		return errors.New("请填写有效的 HTTPS 检测地址，不含账号、查询参数或片段")
	}
	if c.Selected != "" && c.index(c.Selected) < 0 {
		return errors.New("找不到已启用的 VMess 线路，停止加载以防误用默认出口")
	}
	return nil
}
func validProbeURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || !wire.ValidText(raw, 1024) || u.Scheme != "https" || u.User != nil || strings.ContainsAny(raw, "?#") || strings.HasSuffix(u.Host, ":") {
		return false
	}
	if _, err = wire.NormalizeHost(u.Hostname()); err != nil {
		return false
	}
	if u.Port() != "" {
		_, err = wire.ParseTarget(u.Host)
	}
	return err == nil
}

var base64URLToStd = strings.NewReplacer("-", "+", "_", "/")

func parseLine(raw string) (vmessLine, error) {
	var l vmessLine
	const prefix = "vmess://"
	if len(raw) > 16384 || len(raw) <= len(prefix) || !strings.EqualFold(raw[:len(prefix)], prefix) {
		return l, errors.New("需要 vmess:// 分享链接，单条不能超过 16 KB")
	}
	encoded := base64URLToStd.Replace(strings.TrimRight(raw[len(prefix):], "="))
	data, err := base64.RawStdEncoding.DecodeString(encoded)
	var v struct {
		V, Port, Aid                                                json.Number
		Ps, Add, ID, Scy, Net, Type, Host, Path, TLS, SNI, ALPN, FP string
		AllowInsecure, SkipCertVerify                               json.RawMessage
	}
	if err != nil || json.Unmarshal(data, &v) != nil || (v.V != "" && v.V != "2") {
		return l, errors.New("无法解析 v2rayN Base64 JSON 链接")
	}
	address, err := wire.ParseTarget(net.JoinHostPort(strings.TrimSpace(v.Add), string(v.Port)))
	if err != nil {
		return l, errors.New("服务器地址或端口无效")
	}
	id, err := uuid.FromString(v.ID)
	if err != nil || id == uuid.Nil {
		return l, errors.New("UUID 无效")
	}
	e := lineEndpoint{Address: address.String(), UUID: id.String(), Cipher: strings.ToLower(v.Scy), Transport: strings.ToLower(v.Net)}
	if v.Aid != "" {
		e.AlterID, err = strconv.Atoi(string(v.Aid))
		if err != nil || e.AlterID < 0 || e.AlterID > 65535 {
			return l, errors.New("额外 ID 超出范围")
		}
	}
	switch e.Cipher {
	case "":
		e.Cipher = "auto"
	case "auto", "aes-128-gcm", "chacha20-poly1305":
	default:
		return l, errors.New("加密方式仅支持 auto、aes-128-gcm 和 chacha20-poly1305")
	}
	if v.Type != "" && v.Type != "none" {
		return l, errors.New("暂不支持额外的传输头类型")
	}
	switch e.Transport {
	case "", "tcp", "raw":
		e.Transport = "tcp"
	case "ws":
		e.Path = v.Path
		if e.Path == "" {
			e.Path = "/"
		}
		u, parseErr := url.ParseRequestURI(e.Path)
		if parseErr != nil || !strings.HasPrefix(e.Path, "/") || strings.HasPrefix(e.Path, "//") || u.IsAbs() || strings.Contains(e.Path, "#") || !wire.ValidText(e.Path, 2048) {
			return l, errors.New("WebSocket 路径无效")
		}
		if v.Host != "" {
			if h, err := wire.NormalizeHost(v.Host); err == nil {
				e.Host = h
				if strings.Contains(h, ":") {
					e.Host = "[" + h + "]"
				}
			} else if t, err := wire.ParseTarget(v.Host); err == nil {
				e.Host = t.String()
			} else {
				return l, errors.New("WebSocket Host 无效")
			}
		}
	default:
		return l, errors.New("暂仅支持 TCP 和 WebSocket 传输")
	}
	switch strings.ToLower(v.TLS) {
	case "tls":
		e.TLS = true
		e.SNI = v.SNI
		if e.SNI == "" {
			e.SNI = address.Host
			if e.Host != "" {
				e.SNI = strings.Trim(e.Host, "[]")
				if host, _, err := net.SplitHostPort(e.Host); err == nil {
					e.SNI = host
				}
			}
		}
		if e.SNI, err = wire.NormalizeHost(e.SNI); err != nil {
			return l, errors.New("TLS 服务器名称无效")
		}
	case "", "none":
	default:
		return l, errors.New("不支持该安全传输类型")
	}
	for _, flag := range []json.RawMessage{v.AllowInsecure, v.SkipCertVerify} {
		switch strings.ToLower(strings.Trim(string(flag), "\"")) {
		case "", "0", "false", "null":
		default:
			return l, errors.New("不允许关闭 TLS 证书校验")
		}
	}
	if e.TLS && ((v.FP != "" && v.FP != "none") || (v.ALPN != "" && !(e.Transport == "ws" && slices.Contains(strings.Split(v.ALPN, ","), "http/1.1")))) {
		return l, errors.New("暂不支持指定的 TLS 指纹或 ALPN")
	}
	l.ID = randomHex(8)
	l.Name = strings.TrimSpace(v.Ps)
	if !wire.ValidText(l.Name, 80) {
		return l, errors.New("名称须为 80 字以内的可见文字")
	}
	name := strings.ToLower(l.Name)
	if name == "" || strings.Contains(name, "://") || strings.Contains(name, strings.ToLower(v.ID)) || strings.Contains(strings.ReplaceAll(name, "-", ""), strings.ReplaceAll(e.UUID, "-", "")) {
		l.Name = "线路 " + l.ID[:6]
	}
	l.Endpoint = e
	return l, nil
}

type importReport struct {
	Added      int      `json:"added"`
	Duplicates int      `json:"duplicates"`
	Errors     []string `json:"errors"`
}

func (s *Service) importLines(raw string) (importReport, error) {
	result := importReport{Errors: []string{}}
	next := s.st
	next.Lines.Nodes = slices.Clone(next.Lines.Nodes)
	seen := map[lineEndpoint]bool{}
	for _, l := range next.Lines.Nodes {
		seen[l.Endpoint] = true
	}
	count := 0
	for i, part := range strings.Split(strings.TrimPrefix(raw, "\ufeff"), "\n") {
		row := strings.TrimSpace(part)
		if row == "" {
			continue
		}
		count++
		if count > maxLines {
			return importReport{}, fmt.Errorf("单次最多导入 %d 条线路", maxLines)
		}
		l, err := parseLine(row)
		switch {
		case err != nil:
			result.Errors = append(result.Errors, fmt.Sprintf("第 %d 行 · %s", i+1, err))
		case seen[l.Endpoint]:
			result.Duplicates++
		case len(next.Lines.Nodes) >= maxTotalLines:
			result.Errors = append(result.Errors, fmt.Sprintf("第 %d 行 · 已达到 %d 条容量上限", i+1, maxTotalLines))
		default:
			seen[l.Endpoint] = true
			next.Lines.Nodes = append(next.Lines.Nodes, l)
			result.Added++
		}
	}
	if count == 0 {
		return result, errors.New("请粘贴 VMess 链接")
	}
	if result.Added > 0 {
		if err := s.save(next); err != nil {
			return result, err
		}
		s.emit("admin", "", fmt.Sprintf("导入 %d 条 VMess 线路", result.Added))
	}
	return result, nil
}
