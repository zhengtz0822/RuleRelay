package receiver

import (
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"rule-relay/internal/wire"
)

type routePlan struct {
	Primary string   `json:"primary"`
	Backups []string `json:"backups"`
	Active  string   `json:"active"`
}

type routeGroup struct {
	ID   string    `json:"id"`
	Name string    `json:"name"`
	Plan routePlan `json:"plan"`
}

type resolvedRoute struct {
	out           exit
	origin, label string
}

func (plan routePlan) contains(id string) bool {
	return id != "" && (plan.Primary == id || slices.Contains(plan.Backups, id))
}
func (plan routePlan) chosen() string {
	if plan.Active != "" {
		return plan.Active
	}
	return plan.Primary
}

func (st state) references() map[string]bool {
	refs := map[string]bool{}
	add := func(p routePlan) {
		if p.Primary != "" {
			refs[p.Primary] = true
		}
		for _, id := range p.Backups {
			refs[id] = true
		}
	}
	if st.Lines.Selected != "" {
		refs[st.Lines.Selected] = true
	}
	for _, g := range st.Groups {
		add(g.Plan)
	}
	for _, p := range st.Peers {
		add(p.Plan)
	}
	return refs
}

func (st *state) pruneWithdrawn() {
	if !slices.ContainsFunc(st.Lines.Nodes, func(l vmessLine) bool { return l.Withdrawn }) {
		return
	}
	refs := st.references()
	st.Lines.Nodes = slices.DeleteFunc(slices.Clone(st.Lines.Nodes), func(l vmessLine) bool { return l.Withdrawn && !refs[l.ID] })
}

func (c lineConfig) label(id string) string {
	if i := c.index(id); i >= 0 {
		l := c.Nodes[i]
		return c.sourceName(l.Source) + " / " + l.Name
	}
	return ""
}

func (c lineConfig) validatePlan(plan routePlan, group bool) error {
	if plan.Primary == "" {
		if group || len(plan.Backups) > 0 || plan.Active != "" {
			return errors.New("请选择主线路")
		}
		return nil
	}
	base := c.index(plan.Primary)
	if base < 0 {
		return errors.New("主线路已不存在，请刷新")
	}
	seen := map[string]bool{plan.Primary: true}
	for _, id := range plan.Backups {
		i := c.index(id)
		if i < 0 || seen[id] || c.Nodes[i].Source != c.Nodes[base].Source {
			return errors.New("备用线路必须来自同一来源，且不能重复或与主线路相同")
		}
		seen[id] = true
	}
	if !seen[plan.chosen()] {
		return errors.New("实际出口超出授权线路范围")
	}
	return nil
}

func (st *state) compileRoutes(p *policy) error {
	if st.Groups == nil {
		st.Groups = []routeGroup{}
	}
	groups := map[string]routeGroup{}
	names := map[string]bool{}
	for _, g := range st.Groups {
		name := strings.ToLower(strings.TrimSpace(g.Name))
		if g.ID == "" || groups[g.ID].ID != "" || name == "" || names[name] || !wire.ValidText(g.Name, 48) {
			return errors.New("分组名称需唯一，长度为 1 到 48 个字符")
		}
		if err := st.Lines.validatePlan(g.Plan, true); err != nil {
			return err
		}
		groups[g.ID] = g
		names[name] = true
	}
	p.routes = map[int]resolvedRoute{}
	for _, u := range st.Peers {
		if _, exists := p.routes[u.ID]; exists {
			return errors.New("参与者编号重复")
		}
		if err := st.Lines.validatePlan(u.Plan, false); err != nil {
			return err
		}
		g, ok := groups[u.GroupID]
		if u.GroupID != "" && !ok {
			return errors.New("参与者所属分组不存在")
		}
		id, origin := st.Lines.Selected, "全局"
		if ok {
			id, origin = g.Plan.chosen(), "分组 · "+g.Name
		}
		if u.Plan.Primary != "" {
			id, origin = u.Plan.chosen(), "个人"
		}
		r := resolvedRoute{out: p.exit, origin: origin, label: "系统网络"}
		if id != "" {
			i := st.Lines.index(id)
			if i < 0 {
				return errors.New("指定出口不存在")
			}
			r.out = exit{line: &st.Lines.Nodes[i]}
			r.label = st.Lines.label(id)
		} else if st.Net.Proxy != "" {
			r.label = "外部代理"
		}
		p.routes[u.ID] = r
	}
	return nil
}

func (s *Service) routingStatus() map[int]any {
	live := map[int]map[string]int{}
	for c := range s.streams {
		if c.Conn == nil {
			continue
		}
		if live[c.peerID] == nil {
			live[c.peerID] = map[string]int{}
		}
		live[c.peerID][c.exitName]++
	}
	rows := map[int]any{}
	for _, p := range s.st.Peers {
		r := s.policy.routes[p.ID]
		id := ""
		if r.out.line != nil {
			id = r.out.line.ID
		}
		rows[p.ID] = map[string]any{"groupId": p.GroupID, "plan": p.Plan, "origin": r.origin, "exit": r.label, "effectiveId": id, "live": live[p.ID]}
	}
	return rows
}

type routeRequest struct {
	Op       string
	ID, Name string
	PeerID   int
	GroupID  string
	Primary  string
	Backups  []string
	Members  []int
}

func (c lineConfig) editedPlan(old routePlan, req routeRequest, group bool) (routePlan, error) {
	plan := routePlan{Primary: req.Primary, Backups: req.Backups}
	if old.Primary == plan.Primary && slices.Equal(old.Backups, plan.Backups) {
		plan.Active = old.Active
	}
	if err := c.validatePlan(plan, group); err != nil {
		return plan, err
	}
	for _, l := range c.Nodes {
		if l.Withdrawn && plan.contains(l.ID) && !old.contains(l.ID) {
			return plan, errors.New("不能新增已下架的线路")
		}
	}
	return plan, nil
}

func (s *Service) manageRoutes(w http.ResponseWriter, r *http.Request, group bool) error {
	var req routeRequest
	if err := decode(w, r, &req, 256<<10); err != nil {
		return err
	}
	next := s.st
	next.Peers = slices.Clone(next.Peers)
	detail, who := "", ""
	if !group {
		i := slices.IndexFunc(next.Peers, func(p peer) bool { return p.ID == req.PeerID })
		if i < 0 || req.Op != "save" {
			return errors.New("请选择有效参与者")
		}
		u := &next.Peers[i]
		plan, err := next.Lines.editedPlan(u.Plan, req, false)
		if err != nil {
			return err
		}
		u.Plan, u.GroupID = plan, req.GroupID
		who = u.Name
		detail = "更新个人出口与分组"
	} else {
		next.Groups = slices.Clone(next.Groups)
		i := slices.IndexFunc(next.Groups, func(g routeGroup) bool { return g.ID == req.ID })
		if req.ID != "" && i < 0 {
			return errors.New("分组不存在")
		}
		switch req.Op {
		case "remove":
			if i < 0 {
				return errors.New("请选择要移除的分组")
			}
			if slices.ContainsFunc(next.Peers, func(u peer) bool { return u.GroupID == req.ID }) {
				return errors.New("请先移走分组成员")
			}
			detail = "移除分组 · " + next.Groups[i].Name
			next.Groups = slices.Delete(next.Groups, i, i+1)
		case "save":
			if req.ID == "" {
				i = len(next.Groups)
				next.Groups = append(next.Groups, routeGroup{ID: randomHex(8)})
			}
			g := &next.Groups[i]
			plan, err := next.Lines.editedPlan(g.Plan, req, true)
			if err != nil {
				return err
			}
			g.Plan, g.Name = plan, strings.TrimSpace(req.Name)
			if req.Members != nil {
				members := map[int]bool{}
				for _, id := range req.Members {
					members[id] = true
				}
				for j := range next.Peers {
					u := &next.Peers[j]
					if members[u.ID] {
						u.GroupID = g.ID
						delete(members, u.ID)
					} else if u.GroupID == g.ID {
						u.GroupID = ""
					}
				}
				if len(members) != 0 {
					return errors.New("成员已变更，请刷新后重试")
				}
			}
			detail = fmt.Sprintf("保存分组 · %s · %s", g.Name, next.Lines.label(plan.chosen()))
		default:
			return errors.New("未知分组操作")
		}
	}
	if err := s.save(next); err != nil {
		return err
	}
	s.stopAutoCheck()
	if !group {
		r := s.policy.routes[req.PeerID]
		detail += " · " + r.origin + " · " + r.label
	}
	s.emit("admin", who, detail)
	return nil
}
