package receiver

import (
	"context"
	"crypto/x509"
	"errors"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"
)

// All state here is guarded by Service.mu. Network calls use immutable copies.
type lineChecks struct {
	roots     *x509.CertPool // nil uses system roots for HTTPS probes
	ctx       context.Context
	cancel    context.CancelFunc
	work      sync.WaitGroup
	results   map[string]measurement
	pending   map[string]bool
	abort     context.CancelFunc
	automatic bool
}

type lineView struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Transport  string `json:"transport"`
	TLS        bool   `json:"tls"`
	Testing    bool   `json:"testing"`
	Subscribed bool   `json:"subscribed"`
	Source     string `json:"source"`
	Referenced bool   `json:"referenced"`
	Withdrawn  bool   `json:"withdrawn"`
	measurement
}

func (s *Service) lineStatus() map[string]any {
	cfg := s.st.Lines
	rows := make([]lineView, 0, len(cfg.Nodes))
	refs := s.st.references()
	for _, l := range cfg.Nodes {
		rows = append(rows, lineView{
			ID: l.ID, Name: l.Name, Transport: l.Endpoint.Transport, TLS: l.Endpoint.TLS,
			Subscribed: l.Subscribed, Withdrawn: l.Withdrawn,
			Source: l.Source, Referenced: refs[l.ID],
			Testing: s.checks.pending[l.ID], measurement: s.checks.results[l.ID],
		})
	}
	feeds := make([]map[string]any, 0, len(cfg.Feeds))
	for _, f := range cfg.Feeds {
		feeds = append(feeds, s.subscriptionStatus(f))
	}
	legacy := s.subscriptionStatus(subscription{})
	if len(feeds) == 1 {
		legacy = feeds[0]
	}
	return map[string]any{"nodes": rows, "selected": cfg.Selected, "auto": cfg.Auto, "probeURL": cfg.ProbeURL, "busy": s.checks.abort != nil, "subscriptions": feeds, "subscription": legacy}
}

func (s *Service) manageLine(w http.ResponseWriter, r *http.Request, action string) error {
	next := s.st
	cfg := &next.Lines
	if action == "settings" {
		var req struct {
			ProbeURL string
			Auto     bool
		}
		if err := decode(w, r, &req, 8192); err != nil {
			return err
		}
		changed := cfg.ProbeURL != strings.TrimSpace(req.ProbeURL)
		cfg.ProbeURL = strings.TrimSpace(req.ProbeURL)
		cfg.Auto = req.Auto
		if cfg.ProbeURL == "" {
			return errors.New("请填写 HTTPS 检测地址")
		}
		if err := s.save(next); err != nil {
			return err
		}
		if changed {
			if s.checks.abort != nil {
				s.checks.abort()
			}
			clear(s.checks.results)
		}
		if !cfg.Auto {
			s.stopAutoCheck()
		}
		s.emit("admin", "", "已更新 VMess 测速与自动切换设置")
		return nil
	}
	var req struct{ ID string }
	if err := decode(w, r, &req, 1024); err != nil {
		return err
	}
	if action == "test" {
		return s.beginCheck(req.ID, false)
	}
	if action == "restore" {
		return s.selectLine("", "已恢复默认出口")
	}
	i := cfg.index(req.ID)
	if i < 0 {
		return errors.New("线路不存在，请刷新列表")
	}
	l := cfg.Nodes[i]
	switch action {
	case "select":
		if l.Withdrawn {
			return errors.New("已下架线路不能再启用")
		}
		return s.selectLine(l.ID, "手动启用 VMess 线路 · "+l.Name)
	case "delete":
		if l.Subscribed {
			return errors.New("订阅线路由来源统一管理，请在订阅设置中操作")
		}
		if next.references()[l.ID] {
			return errors.New("请先解除该线路的全局、分组或个人引用")
		}
		cfg.Nodes = slices.Delete(slices.Clone(cfg.Nodes), i, i+1)
		if err := s.save(next); err != nil {
			return err
		}
		delete(s.checks.results, l.ID)
		if s.checks.abort != nil && (s.checks.automatic || s.checks.pending[l.ID]) {
			s.checks.abort()
		}
		s.emit("admin", "", "已移除 VMess 线路 · "+l.Name)
		return nil
	}
	return errors.New("不支持的线路操作")
}

func (s *Service) selectLine(id, detail string) error {
	next := s.st
	next.Lines.Selected = id
	if err := s.save(next); err != nil {
		return err
	}
	s.stopAutoCheck()
	s.emit("admin", "", detail)
	return nil
}

func (s *Service) startChecks() {
	c := &s.checks
	c.ctx, c.cancel = context.WithCancel(context.Background())
	c.results = map[string]measurement{}
	c.work.Go(func() {
		timer := time.NewTicker(time.Minute)
		defer timer.Stop()
		for {
			select {
			case <-c.ctx.Done():
				return
			case <-timer.C:
				s.mu.Lock()
				s.scheduleSubscription(now())
				if s.data != nil && s.st.needsChecks() && c.abort == nil {
					_ = s.beginCheck("", true)
				}
				s.mu.Unlock()
			}
		}
	})
}

func (s *Service) stopAutoCheck() {
	if s.checks.automatic && s.checks.abort != nil {
		s.checks.abort()
	}
}

func (s *Service) beginCheck(id string, auto bool) error {
	cfg, c := s.st.Lines, &s.checks
	if c.ctx.Err() != nil {
		return errors.New("管理服务正在关闭")
	}
	if c.abort != nil {
		return errors.New("已有测速任务运行中")
	}
	if len(cfg.Nodes) == 0 {
		return errors.New("请先导入线路")
	}
	waiting := slices.Clone(cfg.Nodes)
	if auto {
		waiting = nil
		if cfg.Auto {
			id = cfg.Selected
		}
	}
	if id != "" {
		i := cfg.index(id)
		if i < 0 {
			return errors.New("线路不存在")
		}
		waiting = []vmessLine{cfg.Nodes[i]}
	}
	ctx, cancel := context.WithCancel(c.ctx)
	c.abort, c.automatic = cancel, auto
	c.pending = map[string]bool{}
	for _, l := range waiting {
		c.pending[l.ID] = true
	}
	c.work.Go(func() {
		defer cancel()
		defer func() {
			s.mu.Lock()
			c.abort, c.pending, c.automatic = nil, nil, false
			s.mu.Unlock()
		}()
		if auto {
			s.checkAssignedRoutes(ctx, cfg)
		}
		if ctx.Err() == nil {
			s.runChecks(ctx, cfg, waiting, auto)
		}
	})
	return nil
}

// Check the active node first. Only probe alternatives on failure, four at a
// time. A manual switch, settings change or stop invalidates automatic work.
func (s *Service) runChecks(ctx context.Context, cfg lineConfig, nodes []vmessLine, auto bool) {
	for len(nodes) > 0 {
		batch := nodes[:min(4, len(nodes))]
		nodes = nodes[len(batch):]
		results := s.probeBatch(ctx, cfg, batch)
		if ctx.Err() != nil {
			return
		}
		if auto {
			s.mu.Lock()
			done := s.finishAutoBatch(ctx, cfg, batch, results, &nodes)
			s.mu.Unlock()
			if done {
				return
			}
		}
	}
}

func (s *Service) finishAutoBatch(ctx context.Context, cfg lineConfig, batch []vmessLine, results []measurement, queue *[]vmessLine) bool {
	if ctx.Err() != nil || s.data == nil || !s.st.Lines.Auto || s.st.Lines.Selected != cfg.Selected {
		return true
	}
	primary := cfg.index(cfg.Selected)
	if primary < 0 {
		return true
	}
	allowed := func(l vmessLine) bool { return l.Source == cfg.Nodes[primary].Source && !l.Withdrawn }
	best := -1
	for i, r := range results {
		if allowed(batch[i]) && r.Latency > 0 && (best < 0 || r.Latency < results[best].Latency) {
			best = i
		}
	}
	if best >= 0 {
		l := batch[best]
		if l.ID != cfg.Selected {
			if err := s.selectLine(l.ID, "自动切换 VMess 线路 · "+l.Name); err != nil {
				s.emit("error", "", "自动切换未能保存，继续保留原线路")
			}
		}
		return true
	}
	if batch[0].ID == cfg.Selected {
		for _, l := range cfg.Nodes {
			if l.ID != cfg.Selected && allowed(l) {
				*queue = append(*queue, l)
			}
		}
	}
	if len(*queue) == 0 {
		s.emit("error", "", "VMess 检测失败，无可用备用线路，保留当前出口")
		return true
	}
	for _, l := range *queue {
		s.checks.pending[l.ID] = true
	}
	return false
}
func (s *Service) probeBatch(ctx context.Context, cfg lineConfig, batch []vmessLine) []measurement {
	var workers sync.WaitGroup
	results := make([]measurement, len(batch))
	for i, l := range batch {
		workers.Go(func() {
			result := measure(ctx, l, cfg.ProbeURL, s.checks.roots)
			s.mu.Lock()
			defer s.mu.Unlock()
			if ctx.Err() == nil && s.st.Lines.index(l.ID) >= 0 {
				s.checks.results[l.ID] = result
				results[i] = result
			}
			delete(s.checks.pending, l.ID)
		})
	}
	workers.Wait()
	return results
}
