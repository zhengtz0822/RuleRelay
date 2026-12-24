import { useEffect, useRef, useState } from "react";
import {
  Alert,
  App,
  Button,
  Input,
  InputNumber,
  Modal,
  Popconfirm,
  Select,
  Table,
  Tag,
} from "antd";
import {
  SearchOutlined,
  PlusOutlined,
  CloudUploadOutlined,
  UploadOutlined,
  DownloadOutlined,
  ArrowUpOutlined,
  ArrowDownOutlined,
} from "@ant-design/icons";
import { api, download, type Rule, type Props, type Policy } from "./api";
const actions = { relay: "经接收端", direct: "本机直连", block: "阻断" };
export function Rules({ s, refresh }: Props) {
  const { message, modal } = App.useApp();
  const [snapshot, load] = useState<Policy>(),
    [rows, set] = useState<Rule[]>([]),
    [q, search] = useState(""),
    [busy, wait] = useState(false);
  const [edit, change] = useState<Rule & { i: number }>(),
    [filter, choose] = useState("all");
  const file = useRef<HTMLInputElement>(null);
  const dirty = snapshot != null && rows !== snapshot.rules;
  const conflict = snapshot && snapshot.version !== s.version;
  const options = Object.entries(actions).map(([value, label]) => ({
    value,
    label,
  }));
  const reload = () =>
    api<Policy>("rules")
      .then((r) => {
        load(r);
        set(r.rules);
      })
      .catch((e) => message.error(e.message));
  useEffect(() => {
    if (!dirty) void reload();
  }, [s.version]);
  useEffect(() => {
    const warn = (e: BeforeUnloadEvent) => {
      e.preventDefault();
      e.returnValue = true;
    };
    if (dirty) window.addEventListener("beforeunload", warn);
    return () => window.removeEventListener("beforeunload", warn);
  }, [dirty]);
  async function publish() {
    wait(true);
    try {
      await api("rules", { rules: rows, version: snapshot?.version });
      await reload();
      await refresh();
      message.success("已发布，在线客户端将自动同步");
    } catch (e) {
      message.error((e as Error).message);
    } finally {
      wait(false);
    }
  }
  const move = (from: number, to: number) => {
    const next = [...rows];
    next.splice(to, 0, ...next.splice(from, 1));
    set(next);
  };
  function apply() {
    if (!edit) return;
    const { i, host, port, action } = edit;
    const name = host.trim().toLowerCase();
    if (!name || name.includes("/") || name.includes(" "))
      return message.error("请输入域名、通配域名或 IP 地址");
    if (rows.some((v, j) => i !== j && v.host === name && v.port === port))
      return message.error("已有相同目标和端口，请编辑原规则");
    const copy = [...rows];
    copy[i] = { host: name, port, action };
    set(copy);
    change(undefined);
    search("");
    choose("all");
  }
  async function read(f: File) {
    try {
      if (f.size > 4194304) throw Error("规则文件超过 4 MiB");
      const json = JSON.parse(await f.text()),
        list = Array.isArray(json) ? json : json.rules;
      if (
        !Array.isArray(list) ||
        !list.length ||
        list.some(
          (r) =>
            !r ||
            typeof r.host !== "string" ||
            !Object.hasOwn(actions, r.action) ||
            !Number.isInteger(r.port ?? 0) ||
            (r.port ?? 0) < 0 ||
            (r.port ?? 0) > 65535,
        )
      )
        throw Error("请输入 RuleRelay JSON 数组或包含 rules 的对象");
      const rules: Rule[] = list.map(({ host, port, action }) => ({
        host,
        port: port ?? 0,
        action,
      }));
      const modalRef = modal.confirm({
        title: "导入 " + rules.length + " 条规则",
        content: "先更新页面草稿，发布后才会同步。",
        okText: "追加",
        cancelText: "取消",
        footer: (_, parts) => (
          <div className="row end">
            <parts.CancelBtn />
            <Button
              onClick={() => {
                set(rules);
                modalRef.destroy();
              }}
            >
              替换全部
            </Button>
            <parts.OkBtn />
          </div>
        ),
        onOk: () => set([...rows, ...rules]),
      });
    } catch (e) {
      message.error((e as Error).message);
    }
  }
  const visible = rows
    .map((r, i) => ({ ...r, i }))
    .filter(
      (v) =>
        (filter === "all" || v.action === filter) &&
        v.host.includes(q.trim().toLowerCase()),
    );
  return (
    <>
      <section className="card">
        <div className="bar">
          <h2>规则发布</h2>
          <Tag color={dirty ? "orange" : "success"}>
            {dirty ? "未发布的修改" : "已发布 · " + s.version.slice(0, 10)}
          </Tag>
          <div className="space" />
          {dirty && (
            <Popconfirm
              title="放弃修改并载入最新版本？"
              onConfirm={() => void reload()}
            >
              <Button>撤销修改</Button>
            </Popconfirm>
          )}
          <Button
            disabled={!dirty || !!conflict || !rows.length}
            type="primary"
            loading={busy}
            icon={<CloudUploadOutlined />}
            onClick={publish}
          >
            发布并同步
          </Button>
        </div>
        {conflict && dirty && (
          <Alert
            type="warning"
            title="其他管理员已更新规则。请先导出保留修改，再撤销并重新编辑。"
          />
        )}
        <p>
          按序号从上到下匹配，首条命中即生效，未命中直连。在线客户端约每 15
          秒检查一次，离线设备下次启动时更新。
        </p>
      </section>
      <section className="card">
        <div className="bar">
          <Input
            className="search"
            prefix={<SearchOutlined />}
            placeholder="域名或 IP"
            allowClear
            value={q}
            onChange={(e) => search(e.target.value)}
          />
          <Select
            value={filter}
            onChange={choose}
            style={{ width: 130 }}
            options={[{ label: "所有动作", value: "all" }, ...options]}
          />
          <div className="space" />
          <input
            type="file"
            hidden
            ref={file}
            accept=".json"
            onChange={(e) => {
              const f = e.target.files?.[0];
              if (f) read(f);
              e.target.value = "";
            }}
          />
          <Button
            icon={<UploadOutlined />}
            onClick={() => file.current?.click()}
          >
            导入
          </Button>
          <Button
            icon={<DownloadOutlined />}
            onClick={() =>
              download("rules.json", JSON.stringify(rows, null, 2))
            }
          >
            导出
          </Button>
          <Button
            type="primary"
            disabled={!snapshot}
            icon={<PlusOutlined />}
            onClick={() =>
              change({ host: "", port: 0, action: "relay", i: rows.length })
            }
          >
            新增规则
          </Button>
        </div>
        <Table
          rowKey="i"
          loading={!snapshot}
          dataSource={visible}
          pagination={{
            pageSize: 12,
            showSizeChanger: false,
            showTotal: (total) => "共 " + total + " 条",
          }}
          scroll={{ x: 735 }}
          columns={[
            { title: "序号", width: 70, render: (_, r) => r.i + 1 },
            {
              title: "域名或 IP",
              dataIndex: "host",
              render: (h) => <code className="break">{h}</code>,
            },
            { title: "端口", width: 95, render: (_, r) => r.port || "全部" },
            {
              title: "动作",
              width: 124,
              render: (_, r) => (
                <Tag
                  color={
                    { relay: "blue", direct: "green", block: "red" }[r.action]
                  }
                >
                  {actions[r.action]}
                </Tag>
              ),
            },
            {
              title: "操作",
              width: 202,
              render: (_, r) => (
                <div className="row">
                  <Button
                    size="small"
                    type="text"
                    aria-label="上移"
                    disabled={!r.i}
                    icon={<ArrowUpOutlined />}
                    onClick={() => move(r.i, r.i - 1)}
                  />
                  <Button
                    size="small"
                    type="text"
                    aria-label="下移"
                    disabled={r.i === rows.length - 1}
                    icon={<ArrowDownOutlined />}
                    onClick={() => move(r.i, r.i + 1)}
                  />
                  <Button size="small" type="link" onClick={() => change(r)}>
                    编辑
                  </Button>
                  <Popconfirm
                    title="从草稿移除此规则？"
                    onConfirm={() => set(rows.filter((_, i) => i !== r.i))}
                  >
                    <Button type="link" size="small" danger>
                      删除
                    </Button>
                  </Popconfirm>
                </div>
              ),
            },
          ]}
        />
        <Popconfirm
          title="用内置规则替换当前草稿？"
          onConfirm={async () => {
            try {
              set(await api<Rule[]>("defaults"));
            } catch {
              message.error("读取失败");
            }
          }}
        >
          <Button type="text">恢复内置清单</Button>
        </Popconfirm>
      </section>
      {edit && (
        <Modal
          open
          onCancel={() => change(undefined)}
          onOk={apply}
          okText="保存到草稿"
          title={edit.i === rows.length ? "新增规则" : "编辑规则"}
        >
          <div className="form">
            <label>
              域名或 IP
              <Input
                placeholder="例如 lab.test 或 *.lab.test"
                value={edit.host}
                onChange={(e) => change({ ...edit, host: e.target.value })}
              />
            </label>
            <div className="columns">
              <label>
                端口（0 表示全部）
                <InputNumber
                  min={0}
                  max={65535}
                  precision={0}
                  value={edit.port}
                  onChange={(port) => change({ ...edit, port: port ?? 0 })}
                />
              </label>
              <label>
                动作
                <Select
                  options={options}
                  value={edit.action}
                  onChange={(action) => change({ ...edit, action })}
                />
              </label>
            </div>
            <small>经接收端转发 TCP，匹配该动作的 UDP 在 TUN 中被拒绝。</small>
          </div>
        </Modal>
      )}
    </>
  );
}
