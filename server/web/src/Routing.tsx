import { useState } from "react";
import {
  Alert,
  App,
  Button,
  Empty,
  Input,
  Modal,
  Popconfirm,
  Select,
  Tag,
} from "antd";
import {
  ApartmentOutlined,
  PlusOutlined,
  SwapOutlined,
} from "@ant-design/icons";
import {
  api,
  exitLabel,
  lineLabel,
  sourceLabel,
  type Props,
  type Status,
  type Peer,
  type Group,
  type Plan,
} from "./api";
import "./routing.css";

const blankPlan: Plan = { primary: "", backups: [], active: "" };
const groupName = (s: Status, id: string) =>
  s.groups.find((g) => g.id === id)?.name || "未分组";
const memberIds = (s: Status, id: string) =>
  s.peers.filter((p) => s.routing[p.id]?.groupId === id).map((p) => p.id);
const available = (s: Status, id: string) =>
  s.lines.nodes.find((l) => l.id === id);
function Health({ s, id }: { s: Status; id: string }) {
  const l = available(s, id);
  if (!l) return null;
  if (l.withdrawn) return <Tag color="orange">已下架</Tag>;
  if (l.testing) return <Tag color="processing">测速中</Tag>;
  if (l.error) return <Tag color="error">检测失败</Tag>;
  if (l.latency) return <Tag color="success">{l.latency} ms</Tag>;
  return null;
}

export function RouteDisplay({ s, id }: { s: Status; id: number }) {
  const r = s.routing[id];
  if (!r) return <>—</>;
  const plan = r.plan.primary
    ? r.plan
    : s.groups.find((g) => g.id === r.groupId)?.plan;
  return (
    <div className="routeDisplay">
      <div className="break">{r.exit}</div>
      <div className="routeBadges">
        <small>{r.origin}</small>
        {plan?.active && <Tag color="orange">备用中</Tag>}
        <Health s={s} id={r.effectiveId} />
      </div>
    </div>
  );
}

export function LiveExits({ s, id }: { s: Status; id: number }) {
  const streams = Object.entries(s.routing[id]?.live || {});
  return streams.length ? (
    <div className="routeDisplay">
      {streams.map(([name, n]) => (
        <div key={name} className="break">
          <b className="liveCount">{n}</b> {name}
        </div>
      ))}
    </div>
  ) : (
    <small>暂无连接</small>
  );
}

export function RouteEditor({
  s,
  refresh,
  peer,
  group,
  close,
}: Props & { peer?: Peer; group?: Group; close: () => void }) {
  const { message } = App.useApp();
  const current = peer ? s.routing[peer.id] : undefined;
  const original = current?.plan || group?.plan || blankPlan;
  const [name, setName] = useState(group?.name || "");
  const [groupId, setGroup] = useState(current?.groupId || "");
  const [members, setMembers] = useState<number[]>(() =>
    group ? memberIds(s, group.id) : [],
  );
  const [primary, setPrimary] = useState(original.primary);
  const [backups, setBackups] = useState(original.backups || []);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState("");
  const groupPlan = s.groups.find((g) => g.id === groupId)?.plan;
  const source = available(s, primary)?.source;
  const selected = groupPlan?.active || groupPlan?.primary;
  const inherit = selected ? lineLabel(s, selected) : exitLabel(s);
  const option = (id: string) => ({ value: id, label: lineLabel(s, id) });
  const canPick = (id: string) =>
    !available(s, id)?.withdrawn ||
    original.primary === id ||
    original.backups?.includes(id);
  const options = s.lines.nodes
    .filter((l) => canPick(l.id))
    .map((l) => option(l.id));
  const backupOptions = s.lines.nodes
    .filter((l) => l.source === source && l.id !== primary && canPick(l.id))
    .map((l) => option(l.id));
  const moved = members.filter(
    (id) => s.routing[id]?.groupId && s.routing[id].groupId !== group?.id,
  ).length;
  const detached = group
    ? memberIds(s, group.id).filter((id) => !members.includes(id)).length
    : 0;
  async function save() {
    setSaving(true);
    setError("");
    try {
      if (peer)
        await api("routing", {
          op: "save",
          peerId: peer.id,
          groupId,
          primary,
          backups,
        });
      else
        await api("groups", {
          op: "save",
          id: group?.id || "",
          name: name.trim(),
          primary,
          backups,
          members,
        });
      message.success(peer ? "参与者出口已更新" : "分组已保存");
      close();
      await refresh();
    } catch (e) {
      setError((e as Error).message);
    } finally {
      setSaving(false);
    }
  }
  return (
    <Modal
      open
      title={peer ? "分配出口 · " + peer.name : group ? "编辑分组" : "新建分组"}
      width={580}
      onCancel={() => {
        if (!saving) close();
      }}
      onOk={save}
      okText={peer ? "保存分配" : "保存分组"}
      confirmLoading={saving}
      okButtonProps={{ disabled: !peer && (!name.trim() || !primary) }}
    >
      <div className="form routeForm">
        {peer ? (
          <div>
            <label htmlFor="route-group">所属分组</label>
            <Select
              id="route-group"
              showSearch={{ optionFilterProp: "label" }}
              value={groupId}
              onChange={setGroup}
              options={[
                { value: "", label: "未分组 · 继承全局" },
                ...s.groups.map((g) => ({ value: g.id, label: g.name })),
              ]}
            />
          </div>
        ) : (
          <label>
            分组名称
            <Input
              placeholder="例如 研发组"
              maxLength={48}
              value={name}
              onChange={(e) => setName(e.target.value)}
            />
          </label>
        )}
        <div>
          <label htmlFor="route-primary">
            {peer ? "个人指定线路" : "主线路"}
          </label>
          <Select
            id="route-primary"
            showSearch={{ optionFilterProp: "label" }}
            value={primary || (peer ? "" : undefined)}
            placeholder="搜索来源或线路名称"
            onChange={(id) => {
              setPrimary(id);
              setBackups([]);
            }}
            options={
              peer
                ? [
                    { value: "", label: groupId ? "继承分组" : "继承全局" },
                    ...options,
                  ]
                : options
            }
          />
          {!options.length && <small>请先在「线路管理」导入可用线路。</small>}
          {peer && primary && (
            <small>个人指定优先于分组。选择继承可取消个人指定。</small>
          )}
        </div>
        {primary ? (
          <div>
            <label htmlFor="route-backups">备用线路（选填）</label>
            <Select
              id="route-backups"
              mode="multiple"
              allowClear
              showSearch={{ optionFilterProp: "label" }}
              placeholder="留空固定使用主线路"
              value={backups}
              onChange={setBackups}
              options={backupOptions}
              notFoundContent="同一来源下没有其他可选线路"
            />
            <small>
              仅可选择同一来源。接收期间每分钟检测，主线路失败后按选择顺序切换，恢复后切回。全部失败时不转为直连。
            </small>
          </div>
        ) : (
          peer && <Alert type="info" showIcon title={"继承出口 · " + inherit} />
        )}
        {!peer && (
          <div>
            <label htmlFor="route-members">分组成员</label>
            <Select
              id="route-members"
              mode="multiple"
              allowClear
              maxTagCount={8}
              showSearch={{ optionFilterProp: "label" }}
              placeholder="搜索并选择参与者"
              value={members}
              onChange={setMembers}
              options={s.peers.map((p) => ({
                value: p.id,
                label:
                  p.name +
                  (p.username ? " · " + p.username : "") +
                  "（" +
                  groupName(s, s.routing[p.id].groupId) +
                  "）",
              }))}
            />
            <small>每人只能加入一个组。调整分组保留个人指定线路。</small>
            {(moved > 0 || detached > 0) && (
              <Alert
                type="warning"
                showIcon
                title={
                  moved + " 人将从其他组转入，" + detached + " 人将变为未分组。"
                }
              />
            )}
          </div>
        )}
        {error && <Alert type="error" title={error} showIcon />}
      </div>
    </Modal>
  );
}

export function Groups({ s, refresh }: Props) {
  const { message } = App.useApp();
  const [editor, setEditor] = useState<Group | null>();
  async function remove(g: Group) {
    try {
      await api("groups", { op: "remove", id: g.id });
      await refresh();
      message.success("分组已移除");
    } catch (e) {
      message.error((e as Error).message);
    }
  }
  const assigned = s.peers.filter((p) => s.routing[p.id]?.groupId).length;
  return (
    <>
      <section className="card">
        <div className="bar">
          <h2>出口分组</h2>
          <small>{s.groups.length} 个分组</small>
          <div className="space" />
          <Button
            type="primary"
            icon={<PlusOutlined />}
            onClick={() => setEditor(null)}
          >
            新建分组
          </Button>
        </div>
        <div className="guide">
          <div>
            <b>
              {assigned} 人已分组 · {s.peers.length - assigned} 人未分组
            </b>
            <small>
              个人指定优先，随后使用分组线路。未分组且未单独指定的账号使用全局出口。
            </small>
          </div>
          <Button icon={<SwapOutlined />} href="#peers">
            分配个人出口
          </Button>
        </div>
        {s.groups.length === 0 && (
          <Empty
            image={Empty.PRESENTED_IMAGE_SIMPLE}
            description="创建分组后，可以为多位参与者统一选择主备线路。"
          />
        )}
      </section>
      <div className="routeGrid">
        {s.groups.map((g) => {
          const ids = memberIds(s, g.id);
          const plan = g.plan;
          const line = available(s, plan.active || plan.primary);
          const users = ids.filter((id) => !s.routing[id].plan.primary);
          return (
            <section className="card groupCard" key={g.id}>
              <div className="routeTop">
                <h2 className="break">
                  <ApartmentOutlined /> {g.name}
                </h2>
                {plan.active ? (
                  <Tag color="orange">备用中</Tag>
                ) : plan.backups?.length ? (
                  <Tag color="blue">自动切换</Tag>
                ) : (
                  <Tag>固定线路</Tag>
                )}
              </div>
              <div className="groupExit">
                <small>{sourceLabel(s, line?.source || "")} · 新连接出口</small>
                <div className="routeBadges">
                  <strong className="break">{line?.name}</strong>
                  {line && <Health s={s} id={line.id} />}
                </div>
                {plan.active && (
                  <small className="break">
                    主线路 · {lineLabel(s, plan.primary)}
                  </small>
                )}
                <small className="break">
                  备用顺序 ·{" "}
                  {plan.backups
                    ?.map((id) => available(s, id)?.name)
                    .join(" → ") || "未配置"}
                </small>
              </div>
              <div className="routeBadges">
                <span>{ids.length} 位成员</span>
                <small>
                  {users.length} 人继承 · {ids.length - users.length} 人单独指定
                </small>
              </div>
              <div className="routeBadges">
                {s.peers
                  .filter((p) => ids.includes(p.id))
                  .slice(0, 6)
                  .map((p) => (
                    <Tag key={p.id}>{p.name}</Tag>
                  ))}
                {ids.length > 6 && <small>+{ids.length - 6}</small>}
              </div>
              <div className="routeTop">
                {ids.length ? (
                  <small>移走全部成员后可删除</small>
                ) : (
                  <Popconfirm
                    title={"移除分组「" + g.name + "」？"}
                    onConfirm={() => remove(g)}
                    okText="确认移除"
                  >
                    <Button type="text" danger>
                      移除分组
                    </Button>
                  </Popconfirm>
                )}
                <Button onClick={() => setEditor(g)}>编辑分组</Button>
              </div>
            </section>
          );
        })}
      </div>
      {editor !== undefined && (
        <RouteEditor
          s={s}
          refresh={refresh}
          group={editor || undefined}
          close={() => setEditor(undefined)}
        />
      )}
    </>
  );
}
