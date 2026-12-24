package receiver

import (
	"errors"
	"fmt"
	"net/http"
	"rule-relay/internal/wire"
	"slices"
	"strings"
)

// Only stored in the existing encrypted receiver settings. Do not return this
// struct through status, including when an administrator edits the schedule.
type subscription struct {
	ID, Name                 string
	URL                      string
	Hours                    int
	LastAttempt, LastSuccess int64
	Skipped                  int
	Error                    string
}

func (f subscription) validate() error {
	if f.URL == "" {
		return nil
	}
	if !validSubscriptionURL(f.URL) {
		return errors.New("请填写公网 HTTPS 订阅地址，不能包含用户名、密码或片段")
	}
	switch f.Hours {
	case 0, 1, 6, 12, 24:
		return nil
	default:
		return errors.New("更新间隔可选 1、6、12、24 小时或仅手动")
	}
}

func (f subscription) next() int64 {
	if f.URL == "" || f.Hours == 0 || f.LastAttempt == 0 {
		return 0
	}
	return f.LastAttempt + int64(f.Hours)*3600
}

type subscriptionWorker struct {
	client   *http.Client
	running  map[string]bool
	failures map[string]int64
}

func (c lineConfig) feedIndex(id string) int {
	return slices.IndexFunc(c.Feeds, func(f subscription) bool { return f.ID == id })
}
func (c lineConfig) sourceName(id string) string {
	if i := c.feedIndex(id); i >= 0 {
		return c.Feeds[i].Name
	}
	return "手动导入"
}
func (c *lineConfig) validateFeeds() error {
	if c.Subscription.URL != "" {
		if len(c.Feeds) > 0 {
			return errors.New("存在冲突的订阅配置")
		}
		old := c.Subscription
		old.ID, old.Name = randomHex(8), "原有订阅"
		c.Feeds = []subscription{old}
		c.Subscription = subscription{}
		c.Nodes = slices.Clone(c.Nodes)
		for i, l := range c.Nodes {
			if l.Subscribed {
				c.Nodes[i].Source = old.ID
			}
		}
	}
	ids, names, urls := map[string]bool{}, map[string]bool{}, map[string]bool{}
	for _, f := range c.Feeds {
		name := strings.ToLower(strings.TrimSpace(f.Name))
		if f.ID == "" || ids[f.ID] || name == "" || names[name] || !wire.ValidText(f.Name, 48) || strings.Contains(name, "://") || name == "手动导入" {
			return errors.New("请填写唯一的订阅名称，最多 48 个字符，不能包含链接")
		}
		if f.URL == "" || urls[f.URL] {
			return errors.New("订阅地址为空或已经存在")
		}
		if err := f.validate(); err != nil {
			return err
		}
		ids[f.ID], names[name], urls[f.URL] = true, true, true
	}
	seen := map[string]bool{}
	for _, l := range c.Nodes {
		if l.ID == "" || seen[l.ID] || l.Subscribed != (l.Source != "") || (l.Subscribed && !ids[l.Source]) {
			return errors.New("线路标识或订阅来源无效")
		}
		seen[l.ID] = true
	}
	return nil
}

func (s *Service) subscriptionStatus(f subscription) map[string]any {
	if at := s.feed.failures[f.ID]; at != 0 {
		f.LastAttempt = at
		f.Error = "更新结果无法保存，请检查接收端数据目录"
	}
	return map[string]any{"configured": f.URL != "", "id": f.ID, "name": f.Name, "hours": f.Hours, "busy": s.feed.running[f.ID],
		"lastAttempt": f.LastAttempt, "lastSuccess": f.LastSuccess, "nextAt": f.next(), "skipped": f.Skipped, "error": f.Error}
}

func (s *Service) manageSubscription(w http.ResponseWriter, r *http.Request, action string) error {
	var req struct {
		ID, Name, URL string
		Hours         *int
		Create        bool
	}
	if err := decode(w, r, &req, 32<<10); err != nil {
		return err
	}
	next := s.st
	cfg := &next.Lines
	cfg.Feeds = slices.Clone(cfg.Feeds)
	req.Name = strings.TrimSpace(req.Name)
	// The old console had a single, unnamed subscription. It must never modify
	// an arbitrary source once several exist.
	if req.ID == "" && !req.Create && req.Name == "" && len(cfg.Feeds) > 0 {
		if len(cfg.Feeds) != 1 {
			return errors.New("请指定订阅")
		}
		req.ID = cfg.Feeds[0].ID
	}
	i := cfg.feedIndex(req.ID)
	if req.ID != "" && i < 0 {
		return errors.New("订阅已不存在")
	}
	if s.feed.running[req.ID] {
		return errors.New("当前订阅更新中，请稍后再操作")
	}
	if action == "" {
		if i < 0 {
			if len(cfg.Feeds) >= 32 {
				return errors.New("最多添加 32 个订阅")
			}
			if req.Name == "" && !req.Create {
				req.Name = "默认订阅"
			}
			i = len(cfg.Feeds)
			cfg.Feeds = append(cfg.Feeds, subscription{ID: randomHex(8), Name: req.Name, Hours: 6})
		}
		f := &cfg.Feeds[i]
		if req.Name != "" {
			f.Name = req.Name
		}
		raw := strings.TrimSpace(req.URL)
		if raw != "" && raw != f.URL {
			*f = subscription{ID: f.ID, Name: f.Name, URL: raw, Hours: f.Hours}
		}
		if req.Hours != nil {
			f.Hours = *req.Hours
		}
		if err := s.save(next); err != nil {
			return err
		}
		s.emit("admin", "", "保存订阅 · "+f.Name)
		if raw != "" {
			delete(s.feed.failures, f.ID)
			return s.beginSubscription(*f)
		}
		s.scheduleSubscription(now())
		return nil
	}
	if i < 0 {
		return errors.New("请先选择订阅")
	}
	f := cfg.Feeds[i]
	switch action {
	case "/refresh":
		return s.beginSubscription(f)
	case "/delete":
		refs := next.references()
		for _, l := range cfg.Nodes {
			if l.Source == f.ID && refs[l.ID] {
				return errors.New("请先解除全局、分组或个人对该订阅线路的引用")
			}
		}
		cfg.Feeds = slices.Delete(cfg.Feeds, i, i+1)
		cfg.Nodes = slices.DeleteFunc(slices.Clone(cfg.Nodes), func(l vmessLine) bool { return l.Source == f.ID })
		if err := s.saveFeed(next); err != nil {
			return err
		}
		delete(s.feed.failures, f.ID)
		s.emit("admin", "", "移除订阅 · "+f.Name)
		return nil
	}
	return errors.New("不支持的订阅操作")
}

func (s *Service) scheduleSubscription(at int64) {
	for _, f := range s.st.Lines.Feeds {
		if f.Hours == 0 || s.feed.running[f.ID] {
			continue
		}
		f.LastAttempt = max(f.LastAttempt, s.feed.failures[f.ID])
		if at >= f.next() {
			_ = s.beginSubscription(f)
		}
	}
}

func (s *Service) beginSubscription(f subscription) error {
	if s.feed.running[f.ID] {
		return errors.New("已有订阅更新任务")
	}
	ctx := s.checks.ctx
	if ctx.Err() != nil {
		return errors.New("管理服务正在关闭")
	}
	if s.feed.client == nil {
		s.feed.client = subscriptionClient()
	}
	if s.feed.running == nil {
		s.feed.running = map[string]bool{}
		s.feed.failures = map[string]int64{}
	}
	client := s.feed.client
	s.feed.running[f.ID] = true
	s.checks.work.Go(func() {
		incoming, err := fetchSubscription(ctx, client, f.URL)
		s.mu.Lock()
		defer s.mu.Unlock()
		delete(s.feed.running, f.ID)
		next := s.st
		cfg := &next.Lines
		i := cfg.feedIndex(f.ID)
		if ctx.Err() != nil || i < 0 || cfg.Feeds[i].URL != f.URL {
			return
		}
		cfg.Feeds = slices.Clone(cfg.Feeds)
		updated := &cfg.Feeds[i]
		updated.LastAttempt = now()
		if err == nil {
			var lines []vmessLine
			lines, err = cfg.mergeFeed(f.ID, &incoming, next.references())
			if err == nil {
				cfg.Nodes = lines
				updated.LastSuccess = updated.LastAttempt
				updated.Skipped = incoming.skipped
				updated.Error = ""
			}
		}
		if err != nil {
			updated.Error = err.Error()
		}
		if saveErr := s.saveFeed(next); saveErr != nil {
			s.feed.failures[f.ID] = now()
			s.emit("error", "", "无法保存订阅更新 · "+f.Name)
			return
		}
		delete(s.feed.failures, f.ID)
		if err != nil {
			s.emit("error", "", "订阅更新失败 · "+f.Name+" · "+updated.Error)
		} else {
			s.emit("system", "", fmt.Sprintf("订阅更新完成 · %s · 跳过 %d 条", f.Name, updated.Skipped))
		}
	})
	return nil
}

// Only invalidate measurements for removed or changed endpoints. An automatic
// failover job must never switch to a node from the old snapshot.
func (s *Service) saveFeed(next state) error {
	old := s.st.Lines.Nodes
	if err := s.save(next); err != nil {
		return err
	}

	if !slices.Equal(old, next.Lines.Nodes) {
		if s.checks.abort != nil {
			s.checks.abort()
		}
		for _, l := range old {
			i := next.Lines.index(l.ID)
			if i < 0 || next.Lines.Nodes[i].Endpoint != l.Endpoint {
				delete(s.checks.results, l.ID)
			}
		}
	}
	return nil
}

func withoutUUID(e lineEndpoint) lineEndpoint { e.UUID = ""; return e }

// Match complete endpoints first. Permit credential rotation only when exactly
// one old and one new node share all remaining connection parameters.
func (cfg lineConfig) mergeFeed(source string, incoming *feedResult, refs map[string]bool) ([]vmessLine, error) {
	out := make([]vmessLine, 0, len(cfg.Nodes))
	insertAt := -1
	manual := map[lineEndpoint]bool{}
	previous := map[lineEndpoint]vmessLine{}
	byRoute := map[lineEndpoint]vmessLine{}
	oldCount, newCount := map[lineEndpoint]int{}, map[lineEndpoint]int{}
	for _, l := range cfg.Nodes {
		if !l.Subscribed {
			manual[l.Endpoint] = true
			out = append(out, l)
			continue
		}
		if l.Source != source {
			out = append(out, l)
			continue
		}
		if insertAt < 0 {
			insertAt = len(out)
		}
		previous[l.Endpoint] = l
		key := withoutUUID(l.Endpoint)
		byRoute[key] = l
		oldCount[key]++
	}
	for _, l := range incoming.lines {
		newCount[withoutUUID(l.Endpoint)]++
	}
	others := len(out)
	retained := map[string]bool{}
	for _, l := range incoming.lines {
		l.Source = source
		if manual[l.Endpoint] {
			incoming.skipped++
			continue
		}
		old, found := previous[l.Endpoint]
		key := withoutUUID(l.Endpoint)
		if !found && oldCount[key] == 1 && newCount[key] == 1 {
			old, found = byRoute[key]
		}
		if found {
			if l.Name == "线路 "+l.ID[:6] {
				l.Name = old.Name
			}
			l.ID = old.ID
			retained[l.ID] = true
		}
		out = append(out, l)
	}

	for _, l := range cfg.Nodes {
		if l.Source == source && refs[l.ID] && !retained[l.ID] {
			l.Withdrawn = true
			out = append(out, l)
		}
	}
	if len(out) > maxTotalLines {
		return nil, fmt.Errorf("合并后超过 %d 条线路上限，请先释放容量", maxTotalLines)
	}
	// Keep refreshed sources in place. An unchanged feed should not reorder
	// other sources or cancel a running health check.
	if insertAt >= 0 && insertAt < others {
		out = slices.Concat(out[:insertAt], out[others:], out[insertAt:others])
	}
	return out, nil
}
