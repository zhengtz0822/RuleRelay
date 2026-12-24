import { useState } from "react";
import {
  Alert,
  App,
  Button,
  Dropdown,
  Input,
  Modal,
  Popconfirm,
  Switch,
  Table,
  Tag,
} from "antd";
import {
  PlusOutlined,
  MoreOutlined,
  DeleteOutlined,
  DownloadOutlined,
  ArrowRightOutlined,
  SearchOutlined,
} from "@ant-design/icons";
import { api, download, preset, online, type Props, type Peer } from "./api";
import { Copy, Devices } from "./Overview";
import { RouteEditor, RouteDisplay, LiveExits } from "./Routing";
type Invitation = {
  link: string;
  file: { address: string; token: string; version: number };
};
type Edit = Peer & { password: string; token: string; maps: string[][] };
export function People({ s, refresh }: Props) {
  const { message, modal } = App.useApp();
  const [routePeer, setRoutePeer] = useState<Peer>();
  const [edit, set] = useState<Edit>(),
    [inv, invite] = useState<Invitation>(),
    [q, search] = useState(""),
    [loading, busy] = useState(false);
  const change = (data: Partial<Edit>) => edit && set({ ...edit, ...data });
  const start = (
    p: Peer = { id: 0, name: "", username: "", enabled: true, targets: {} },
  ) => set({ ...p, password: "", token: "", maps: Object.entries(p.targets) });
  async function action(body: object) {
    try {
      busy(true);
      await api("peer", body);
      set(undefined);
      message.success("参与者设置已更新");
      await refresh();
    } catch (e) {
      message.error((e as Error).message);
    } finally {
      busy(false);
    }
  }
  const save = () => {
    if (!edit) return;
    const { maps, ...data } = edit;
    const targets = Object.fromEntries(
      maps.map(([a, b]) => [a.trim(), b.trim()]),
    );
    if (Object.keys(targets).length !== maps.length)
      return message.error("请求地址重复");
    if (!data.name.trim()) data.name = data.username;
    return action({ ...data, targets, op: "save" });
  };
  async function openInvite(id: number) {
    try {
      invite(await api<Invitation>("invite", { id }));
    } catch (e) {
      message.error((e as Error).message);
    }
  }
  return (
    <>
      <section className="card">
        <div className="bar">
          <h2>参与者账号</h2>
          <small>{s.peers.length} 人</small>
          <div className="space" />
          <Input
            className="search"
            allowClear
            prefix={<SearchOutlined />}
            placeholder="搜索名称或账号"
            value={q}
            onChange={(e) => search(e.target.value)}
          />
          <Button
            type="primary"
            icon={<PlusOutlined />}
            onClick={() => start()}
          >
            新增参与者
          </Button>
        </div>
        <div className="guide">
          <div>
            客户端入口　<b>{s.entrance}</b>
            <Copy value={s.entrance} />
            <small>
              将 receiver.txt 放在客户端 EXE 旁，首次登录只需账号和密码。
            </small>
          </div>
          <Button onClick={() => preset(s)} icon={<DownloadOutlined />}>
            下载入口文件
          </Button>
        </div>
        <Table<Peer>
          rowKey="id"
          dataSource={s.peers.filter((p) =>
            (p.name + p.username).toLowerCase().includes(q.toLowerCase()),
          )}
          pagination={{
            pageSize: 8,
            hideOnSinglePage: true,
            showSizeChanger: false,
          }}
          scroll={{ x: 1060 }}
          columns={[
            {
              title: "名称 / 登录账号",
              render: (_, p) => (
                <div className="break">
                  <b>{p.name}</b>
                  <div>
                    <small>{p.username || "仅邀请"}</small>
                  </div>
                </div>
              ),
            },
            {
              title: "分组",
              render: (_, p) =>
                s.groups.find((g) => g.id === s.routing[p.id]?.groupId)?.name ||
                "未分组",
            },
            {
              title: "新连接出口",
              render: (_, p) => <RouteDisplay s={s} id={p.id} />,
            },
            {
              title: "实际出口 · 连接数",
              render: (_, p) => <LiveExits s={s} id={p.id} />,
            },
            {
              title: "在线设备",
              render: (_, p) =>
                s.devices.filter(
                  (d) => d.participantId === p.id && online(s, d),
                ).length,
            },
            {
              title: "目标映射",
              render: (_, p) => Object.keys(p.targets).length,
            },
            {
              title: "权限",
              render: (_, p) => (
                <Tag color={p.enabled ? "success" : "default"}>
                  {p.enabled ? "已启用" : "已停用"}
                </Tag>
              ),
            },
            {
              title: "操作",
              width: 275,
              render: (_, p) => (
                <div className="row">
                  <Button
                    type="link"
                    size="small"
                    onClick={() => setRoutePeer(p)}
                  >
                    分配出口
                  </Button>
                  <Button type="link" size="small" onClick={() => start(p)}>
                    编辑
                  </Button>
                  <Button
                    type="link"
                    size="small"
                    disabled={!p.enabled}
                    onClick={() => openInvite(p.id)}
                  >
                    邀请
                  </Button>
                  <Dropdown
                    trigger={["click"]}
                    menu={{
                      items: [
                        { key: "rotate", label: "重置令牌" },
                        { key: "remove", label: "移除参与者", danger: true },
                      ],
                      onClick: ({ key }) =>
                        modal.confirm({
                          title:
                            (key === "rotate"
                              ? "重置令牌并撤销登录设备"
                              : "移除参与者") +
                            " · " +
                            p.name,
                          content:
                            "所有现有连接都将断开，旧令牌和旧邀请将失效。",
                          onOk: () => action({ op: key, id: p.id }),
                        }),
                    }}
                  >
                    <Button
                      aria-label="更多操作"
                      icon={<MoreOutlined />}
                      type="text"
                    />
                  </Dropdown>
                </div>
              ),
            },
          ]}
        />
      </section>
      <Devices s={s} />
      {routePeer && (
        <RouteEditor
          s={s}
          refresh={refresh}
          peer={routePeer}
          close={() => setRoutePeer(undefined)}
        />
      )}
      {edit && (
        <Modal
          title={edit.id ? "编辑参与者" : "新增参与者"}
          open
          onCancel={() => set(undefined)}
          confirmLoading={loading}
          onOk={save}
          okText="保存"
          width={590}
        >
          <div className="form">
            <label>
              备注名称
              <Input
                placeholder="留空时使用账号"
                maxLength={64}
                value={edit.name}
                onChange={(e) => change({ name: e.target.value })}
              />
            </label>
            <div className="columns">
              <label>
                登录账号
                <Input
                  placeholder="仅使用邀请时可留空"
                  autoComplete="off"
                  value={edit.username}
                  onChange={(e) => change({ username: e.target.value })}
                />
              </label>
              <label>
                {edit.id ? "设置新密码" : "登录密码"}
                <Input
                  type="password"
                  autoComplete="new-password"
                  value={edit.password}
                  placeholder={edit.id ? "不修改时留空" : "至少 10 个字符"}
                  onChange={(e) => change({ password: e.target.value })}
                />
              </label>
            </div>
            {edit.id !== 0 && (
              <small>
                修改账号或密码会撤销该账号登录的设备。停用会立即断开连接。
              </small>
            )}
            <div className="row">
              允许连接{" "}
              <Switch
                checked={edit.enabled}
                onChange={(enabled) => change({ enabled })}
              />
            </div>
            <details>
              <summary>高级设置 · 令牌与目标映射</summary>
              <label>
                指定邀请令牌
                <Input
                  type="password"
                  autoComplete="off"
                  placeholder="可选，64 位十六进制字符"
                  value={edit.token}
                  onChange={(e) => change({ token: e.target.value })}
                />
              </label>
              <p>只映射命中转发规则的请求，地址需包含端口。</p>
              {edit.maps.map((pair, i) => (
                <div className="row" key={i}>
                  {pair.map((v, j) => (
                    <div className="row" key={j}>
                      {j === 1 && <ArrowRightOutlined />}
                      <Input
                        placeholder={j ? "实际地址" : "请求地址"}
                        value={v}
                        onChange={(e) =>
                          change({
                            maps: edit.maps.map((row, a) =>
                              a !== i
                                ? row
                                : row.map((x, b) =>
                                    b === j ? e.target.value : x,
                                  ),
                            ),
                          })
                        }
                      />
                    </div>
                  ))}
                  <Button
                    aria-label="删除映射"
                    icon={<DeleteOutlined />}
                    onClick={() =>
                      change({ maps: edit.maps.filter((_, a) => a !== i) })
                    }
                  />
                </div>
              ))}
              <Button
                onClick={() => change({ maps: [...edit.maps, ["", ""]] })}
              >
                添加映射
              </Button>
            </details>
          </div>
        </Modal>
      )}
      {inv && (
        <Modal
          title="兼容邀请"
          open
          onCancel={() => invite(undefined)}
          footer={null}
        >
          <div className="form">
            <Alert
              type="warning"
              showIcon
              title="邀请包含访问凭据，请只发给本人。"
            />
            <div>
              连接地址　{inv.file.address}
              <Copy value={inv.file.address} />
            </div>
            {inv.file.version === 2 && <small>当前规则需要新版客户端。</small>}
            {inv.link ? (
              <div className="row">
                <Input
                  readOnly
                  value={inv.link}
                  onFocus={(e) => e.target.select()}
                />
                <Copy value={inv.link} />
              </div>
            ) : (
              <p>链接过长，请下载邀请文件。</p>
            )}
            <div className="row">
              <Button
                type="primary"
                onClick={() =>
                  download("RuleRelay.rrinvite", JSON.stringify(inv.file))
                }
              >
                下载邀请文件
              </Button>
              <Popconfirm
                title="仅在手动配置客户端时复制令牌"
                onConfirm={() =>
                  navigator.clipboard
                    .writeText(inv.file.token)
                    .then(() => message.success("已复制令牌"))
                }
              >
                <Button>复制令牌</Button>
              </Popconfirm>
            </div>
          </div>
        </Modal>
      )}
    </>
  );
}
