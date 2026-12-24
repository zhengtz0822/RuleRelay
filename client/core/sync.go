package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"sync/atomic"
	"time"

	"rule-relay/internal/wire"
)

// Each request uses one immutable routing table and its own generation's
// HTTP connection pool, including DNS decisions and the initial CONNECT.
type liveProxy struct{ current atomic.Pointer[http.Handler] }

func newLive(h http.Handler) *liveProxy {
	p := &liveProxy{}
	p.current.Store(&h)
	return p
}
func (p *liveProxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	(*p.current.Load()).ServeHTTP(w, r)
}

var revoked = errors.New("接收端拒绝凭据，请重新登录或联系管理员")

func (link *relayLink) checkRules(ctx context.Context, version string) (*wire.Snapshot, error) {
	ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET", "https://"+link.address+wire.RulesPath, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Proxy-Authorization", "Bearer "+link.token)
	req.Header.Set("If-None-Match", `"`+version+`"`)
	tr := &http.Transport{DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
		return link.dialer.NetDialer.DialContext(ctx, network, link.dialAddress)
	}, TLSClientConfig: link.dialer.Config.Clone(), DisableKeepAlives: true}
	resp, err := tr.RoundTrip(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case 304, 404, 405:
		return nil, nil
	case 401, 403, 407:
		return nil, revoked
	case 200:
	default:
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	var next wire.Snapshot
	reader := &io.LimitedReader{R: resp.Body, N: wire.MaxRulesSize + 1}
	d := json.NewDecoder(reader)
	d.DisallowUnknownFields()
	if d.Decode(&next) != nil || d.Decode(new(any)) != io.EOF || reader.N <= 0 {
		return nil, errors.New("规则响应格式错误或超过 4 MiB")
	}
	if err := wire.Validate(next.Rules); err != nil {
		return nil, err
	}
	if wire.Version(next.Rules) != next.Version {
		return nil, errors.New("规则摘要不匹配")
	}
	if next.Version == version {
		return nil, nil
	}
	return &next, nil
}
func reportRules(next *wire.Snapshot) {
	data, _ := json.Marshal(next)
	fmt.Fprintf(os.Stdout, "rule-relay:rules %s\n", data)
	log.Printf("已同步 %d 条规则 · %.10s", len(next.Rules), next.Version)
}

func (config *clientConfig) initialSync(ctx context.Context) (*wire.Snapshot, error) {
	if !config.SyncRules {
		return nil, nil
	}
	if config.DefaultAction != direct || config.Relay.Address == "" {
		return nil, errors.New("自动同步需要接收端并要求默认直连")
	}
	link, err := newRelayLink(config.Relay, &net.Dialer{Timeout: handshakeTimeout})
	if err != nil {
		return nil, err
	}
	next, err := link.checkRules(ctx, wire.Version(config.Rules))
	if errors.Is(err, revoked) {
		return nil, err
	}
	if err != nil {
		log.Printf("暂时无法同步，沿用已保存规则。%v", err)
	}
	if next != nil {
		config.Rules = next.Rules
	}
	return next, nil
}
func (link *relayLink) runUpdates(ctx context.Context, config clientConfig, proxy *liveProxy, tun func(clientConfig) error, initial *wire.Snapshot) {
	if initial != nil {
		reportRules(initial)
	}
	version := wire.Version(config.Rules)
	link.version.Store(&version)
	go link.runPresence(ctx, config.Presence)
	if !config.SyncRules {
		return
	}
	ticker := time.NewTicker(presenceInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		next, err := link.checkRules(ctx, *link.version.Load())
		if err != nil {
			log.Printf("同步失败，保留当前规则。%v", err)
			continue
		}
		if next == nil {
			continue
		}
		proposed := config
		proposed.Rules = next.Rules
		local := proposed
		if tun != nil {
			local = tunBridgeConfig(proposed)
		}
		h, _, err := newClientHandler(local)
		if err != nil {
			log.Printf("规则校验失败。%v", err)
			continue
		}
		if tun != nil {
			if err = tun(proposed); err != nil {
				if ctx.Err() != nil {
					return
				}
				log.Printf("TUN 更新失败，恢复上次配置。%v", err)
				if e := tun(config); e != nil {
					log.Printf("TUN 恢复失败，请检查网络内核。%v", e)
				}
				continue
			}
		}
		proxy.current.Store(&h)
		config = proposed
		link.version.Store(&next.Version)
		select {
		case link.updated <- struct{}{}:
		default:
		}
		reportRules(next)
	}
}
