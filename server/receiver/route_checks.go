package receiver

import (
	"context"
	"slices"
)

func (st state) automaticPlans() []routePlan {
	var plans []routePlan
	for _, g := range st.Groups {
		if len(g.Plan.Backups) > 0 {
			plans = append(plans, g.Plan)
		}
	}
	for _, u := range st.Peers {
		if u.Enabled && len(u.Plan.Backups) > 0 {
			plans = append(plans, u.Plan)
		}
	}
	return plans
}

func (st state) needsChecks() bool {
	return st.Lines.Auto && st.Lines.Selected != "" || len(st.automaticPlans()) > 0
}

// Results are private to one round. Never use a previous manual probe to
// authorize a failover. Shared nodes need only one measurement per round.
func (s *Service) checkAssignedRoutes(ctx context.Context, cfg lineConfig) {
	s.mu.Lock()
	plans := s.st.automaticPlans()
	s.mu.Unlock()
	if ctx.Err() != nil || len(plans) == 0 {
		return
	}
	tested := map[string]measurement{}
	probe := func(ids map[string]bool) {
		var nodes []vmessLine
		s.mu.Lock()
		for _, l := range cfg.Nodes {
			if _, done := tested[l.ID]; done || !ids[l.ID] {
				continue
			}
			if l.Withdrawn {
				tested[l.ID] = measurement{Error: "线路已下架"}
				continue
			}
			nodes = append(nodes, l)
			s.checks.pending[l.ID] = true
		}
		s.mu.Unlock()
		for len(nodes) > 0 && ctx.Err() == nil {
			batch := nodes[:min(4, len(nodes))]
			nodes = nodes[len(batch):]
			for i, result := range s.probeBatch(ctx, cfg, batch) {
				tested[batch[i].ID] = result
			}
		}
	}
	primary, standby := map[string]bool{}, map[string]bool{}
	for _, p := range plans {
		primary[p.Primary] = true
	}
	probe(primary)
	if ctx.Err() != nil {
		return
	}
	for _, p := range plans {
		if tested[p.Primary].Latency == 0 {
			for _, id := range p.Backups {
				standby[id] = true
			}
		}
	}
	probe(standby)
	s.mu.Lock()
	defer s.mu.Unlock()
	if ctx.Err() == nil && s.data != nil {
		s.applyRouteHealth(tested)
	}
}

func (s *Service) applyRouteHealth(results map[string]measurement) {
	next := s.st
	next.Groups = slices.Clone(next.Groups)
	next.Peers = slices.Clone(next.Peers)
	var events []string
	update := func(name string, plan *routePlan) {
		if len(plan.Backups) == 0 {
			return
		}
		if _, ok := results[plan.Primary]; !ok {
			return
		}
		id := plan.Primary
		if results[id].Latency == 0 {
			id = ""
			for _, candidate := range plan.Backups {
				if results[candidate].Latency > 0 {
					id = candidate
					break
				}
			}
		}
		if id == "" {
			s.emit("error", "", name+" · 主备均不可用，保留原出口")
			return
		}
		if id == plan.chosen() {
			return
		}
		plan.Active = id
		action := "自动切换备用线路"
		if id == plan.Primary {
			plan.Active = ""
			action = "自动恢复主线路"
		}
		events = append(events, name+" · "+action+" · "+next.Lines.label(id))
	}
	for i, g := range next.Groups {
		update("分组 "+g.Name, &next.Groups[i].Plan)
	}
	for i, p := range next.Peers {
		if p.Enabled {
			update("个人 "+p.Name, &next.Peers[i].Plan)
		}
	}
	if len(events) == 0 {
		return
	}
	if err := s.save(next); err != nil {
		s.emit("error", "", "无法保存故障切换结果，保留原出口")
		return
	}
	for _, detail := range events {
		s.emit("system", "", detail)
	}
}
