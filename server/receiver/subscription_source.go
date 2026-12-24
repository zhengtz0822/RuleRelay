package receiver

import (
	"context"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"syscall"
	"time"

	"rule-relay/internal/wire"
)

const maxFeedBytes = 2 << 20

var excludedNetworks = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("168.63.129.16/32"), netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("192.0.2.0/24"), netip.MustParsePrefix("192.88.99.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"), netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"), netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("2001::/23"), netip.MustParsePrefix("2001:db8::/32"),
	netip.MustParsePrefix("2002::/16"), netip.MustParsePrefix("3fff::/20"),
}

func isPublicIP(ip netip.Addr) bool {
	ip = ip.Unmap()
	if !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.Zone() != "" {
		return false
	}
	if ip.Is6() && ip.As16()[0]&0xe0 != 0x20 {
		return false
	}
	for _, p := range excludedNetworks {
		if p.Contains(ip) {
			return false
		}
	}
	return true
}

// Check the numeric address of each socket immediately before connect. A
// separate DNS lookup during validation would leave a DNS rebinding window.
func publicSocket(_ context.Context, _ string, address string, _ syscall.RawConn) error {
	addr, err := netip.ParseAddrPort(address)
	if err != nil || !isPublicIP(addr.Addr()) {
		return errors.New("订阅只允许公网地址")
	}
	return nil
}

func publicHost(host string) bool {
	if ip, err := netip.ParseAddr(host); err == nil {
		return isPublicIP(ip)
	}
	return strings.Contains(host, ".") && !strings.HasSuffix(host, ".localhost") && !strings.HasSuffix(host, ".local")
}

func validSubscriptionURL(raw string) bool {
	if len(raw) > 4096 || !wire.ValidText(raw, 4096) || strings.ContainsAny(raw, "# \t\\") {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Host == "" || strings.HasSuffix(u.Host, ":") {
		return false
	}
	h, err := wire.NormalizeHost(u.Hostname())
	if err != nil || !publicHost(h) {
		return false
	}
	if u.Port() != "" {
		_, err = wire.ParseTarget(u.Host)
	}
	return err == nil
}

func subscriptionClient() *http.Client {
	dialer := &net.Dialer{ControlContext: publicSocket}
	return &http.Client{
		Transport: &http.Transport{
			Proxy: nil, DialContext: dialer.DialContext, DisableKeepAlives: true,
			TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12}, MaxResponseHeaderBytes: 64 << 10,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		Timeout:       15 * time.Second,
	}
}

type feedResult struct {
	lines   []vmessLine
	skipped int
}

// Only return fixed error messages and numeric status codes. Errors returned
// by net/http can contain the entire subscription URL, including its token.
func fetchSubscription(ctx context.Context, client *http.Client, raw string) (feedResult, error) {
	var none feedResult
	if !validSubscriptionURL(raw) {
		return none, errors.New("请填写有效的公网 HTTPS 订阅地址")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, raw, nil)
	if err != nil {
		return none, errors.New("无法创建订阅请求")
	}
	req.Header.Set("User-Agent", "RuleRelay/2.3")
	req.Header.Set("Accept", "text/plain, */*;q=0.5")
	resp, err := client.Do(req)
	if err != nil {
		return none, errors.New("无法获取订阅，请检查公网连接、地址与证书")
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		return none, errors.New("订阅地址发生跳转，请直接填写最终 HTTPS 地址")
	}
	if resp.StatusCode != http.StatusOK {
		return none, fmt.Errorf("订阅站点返回 HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxFeedBytes+1))
	if err != nil {
		return none, errors.New("订阅内容下载不完整")
	}
	if len(body) > maxFeedBytes {
		return none, errors.New("订阅响应超过 2 MiB")
	}
	return parseSubscription(string(body))
}

func parseSubscription(text string) (feedResult, error) {
	var result feedResult
	text = strings.TrimSpace(strings.TrimPrefix(text, "\ufeff"))
	if !strings.Contains(text, "://") {
		encoded := strings.Map(func(r rune) rune {
			switch r {
			case '\n', '\r', ' ', '\t':
				return -1
			}
			return r
		}, text)
		data, err := base64.RawStdEncoding.DecodeString(base64URLToStd.Replace(strings.TrimRight(encoded, "=")))
		if err != nil {
			return result, errors.New("无法解析订阅，请使用逐行分享链接或 Base64 列表")
		}
		text = strings.TrimPrefix(string(data), "\ufeff")
	}
	seen := map[lineEndpoint]bool{}
	for row := range strings.SplitSeq(text, "\n") {
		row = strings.TrimSpace(row)
		if row == "" || strings.HasPrefix(row, "#") {
			continue
		}
		l, err := parseLine(row)
		if err != nil || seen[l.Endpoint] {
			result.skipped++
			continue
		}
		host, _, _ := net.SplitHostPort(l.Endpoint.Address)
		if !publicHost(host) {
			result.skipped++
			continue
		}
		if len(result.lines) >= maxLines {
			return feedResult{}, fmt.Errorf("订阅超过 %d 条线路上限", maxLines)
		}
		l.Subscribed = true
		seen[l.Endpoint] = true
		result.lines = append(result.lines, l)
	}
	if len(result.lines) == 0 {
		return result, errors.New("未找到兼容的公网 VMess 线路，请检查订阅格式与传输方式")
	}
	return result, nil
}
