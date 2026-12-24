import { useState } from "react";
import {
  Alert,
  App,
  Button,
  Empty,
  Input,
  Modal,
  Popconfirm,
  Switch,
  Select,
  Table,
  Tag,
  Tooltip,
} from "antd";
import type { TableProps } from "antd";
import {
  CloudServerOutlined,
  DeleteOutlined,
  ImportOutlined,
  NodeIndexOutlined,
  SearchOutlined,
  SettingOutlined,
  ThunderboltOutlined,
} from "@ant-design/icons";
import {
  activeLine,
  sourceLabel,
  api,
  date,
  time,
  type Line,
  type Props,
} from "./api";

import "./lines.css";

type Report = { added: number; duplicates: number; errors: string[] };
const ms = (value: number) => (value ? value + " ms" : "—");
const protocol = (l: Line) =>
  l.transport.toUpperCase() + (l.tls ? " + TLS" : "");
function latency(l: Line) {
  if (l.testing) return <Tag color="processing">测速中</Tag>;
  if (l.error)
    return (
      <Tooltip title={l.error}>
        <Tag color="error">未通过</Tag>
      </Tooltip>
    );
  if (!l.at) return <span className="muted">未测速</span>;
  return <b className="lineSuccess">{ms(l.latency)}</b>;
}

export function Lines({ s, refresh }: Props) {
  const { message } = App.useApp();
  const cfg = s.lines,
    current = activeLine(s),
    count = cfg.nodes.length;
  const base = s.network.proxy ? "外部代理" : "系统网络";
  const [modal, setModal] = useState<"import" | "settings">();
  const [links, setLinks] = useState("");
  const [report, setReport] = useState<Report>();
  const [source, setSource] = useState("*");
  const [filter, setFilter] = useState("");
  const [url, setURL] = useState(cfg.probeURL);
  const [automatic, setAuto] = useState(cfg.auto);
  const [pending, setPending] = useState(false);
  const [warning, setWarning] = useState("");
  const selectedSource =
    !source || cfg.subscriptions.some((f) => f.id === source) ? source : "*";
  const rows = cfg.nodes.filter(
    (l) =>
      (selectedSource === "*" || l.source === selectedSource) &&
      l.name.toLowerCase().includes(filter.trim().toLowerCase()),
  );
  const good = rows.filter((l) => l.latency > 0).length;
  const bad = rows.filter((l) => l.error).length;
  function close() {
    setLinks("");
    setModal(undefined);
    setWarning("");
  }
  async function submit() {
    if (pending) return;
    setPending(true);
    try {
      if (modal === "import") {
        const result = await api<Report>("lines/import", { links });
        setReport(result);
        setFilter("");
        setSource("*");
      } else {
        await api("lines/settings", { probeURL: url, auto: automatic });
        message.success("测速与切换设置已保存");
      }
      close();
      await refresh();
    } catch (err) {
      setWarning((err as Error).message);
    } finally {
      setPending(false);
    }
  }
  async function apply(
    action: "test" | "select" | "restore" | "delete",
    line?: Line,
  ) {
    if (pending) return;
    setPending(true);
    try {
      await api("lines/" + action, { id: line?.id });
      message.success(
        {
          test: "测速已开始",
          select: "新连接将使用 " + line?.name,
          restore: "已恢复" + base,
          delete: "已移除线路",
        }[action],
      );
      await refresh();
    } catch (err) {
      message.error((err as Error).message);
    } finally {
      setPending(false);
    }
  }
  function actions(l: Line) {
    const active = l.id === current?.id;
    const enable = (
      <Button
        size="small"
        type={active ? "text" : "default"}
        disabled={pending || active || l.withdrawn}
        onClick={l.error ? undefined : () => apply("select", l)}
      >
        {active ? "已启用" : "启用"}
      </Button>
    );
    return (
      <div className="lineActions">
        <Button
          type="link"
          size="small"
          disabled={pending || cfg.busy}
          onClick={() => apply("test", l)}
        >
          测速
        </Button>
        {l.error && !active && !l.withdrawn ? (
          <Popconfirm
            title="这条线路最近一次测速未通过"
            description="仍要让新连接使用它吗？"
            okText="仍然启用"
            onConfirm={() => apply("select", l)}
          >
            {enable}
          </Popconfirm>
        ) : (
          enable
        )}
        {l.subscribed || l.referenced ? (
          <Tooltip
            title={
              l.referenced
                ? "请先解除全局、分组或个人引用"
                : "订阅线路由来源统一维护"
            }
          >
            <span>
              <Button
                type="text"
                size="small"
                disabled
                aria-label="订阅管理"
                icon={<DeleteOutlined />}
              />
            </span>
          </Tooltip>
        ) : (
          <Popconfirm
            title={"移除「" + l.name + "」？"}
            description="移除后需要重新导入链接。"
            okText="移除"
            disabled={active || pending}
            onConfirm={() => apply("delete", l)}
          >
            <Button
              size="small"
              type="text"
              aria-label={"移除 " + l.name}
              disabled={active || pending}
              danger
              icon={<DeleteOutlined />}
            />
          </Popconfirm>
        )}
      </div>
    );
  }
  function identity(l: Line) {
    return (
      <div className="lineName">
        <strong className="break">{l.name}</strong>
        {l.withdrawn ? (
          <Tag color="orange">已下架</Tag>
        ) : (
          l.subscribed && <Tag>{sourceLabel(s, l.source)}</Tag>
        )}
        {l.id === current?.id && <Tag color="blue">当前</Tag>}
      </div>
    );
  }
  const columns: TableProps<Line>["columns"] = [
    { title: "线路名称", key: "name", render: (_, l) => identity(l) },
    {
      title: "传输",
      key: "transport",
      width: 108,
      render: (_, l) => <span className="muted">{protocol(l)}</span>,
    },
    {
      title: "连接耗时",
      key: "connect",
      width: 110,
      render: (_, l) => ms(l.connect),
    },
    {
      title: "端到端",
      key: "latency",
      width: 112,
      sorter: (a, b) => (a.latency || Infinity) - (b.latency || Infinity),
      render: (_, l) => latency(l),
    },
    {
      title: "最近测速",
      key: "at",
      width: 106,
      render: (_, l) =>
        l.at ? (
          <Tooltip title={date(l.at)}>
            <span className="muted">{time(l.at)}</span>
          </Tooltip>
        ) : (
          "—"
        ),
    },
    { title: "操作", key: "actions", width: 178, render: (_, l) => actions(l) },
  ];
  const summary =
    report &&
    "新增 " +
      report.added +
      " 条，跳过重复 " +
      report.duplicates +
      " 条，失败 " +
      report.errors.length +
      " 条";
  const subtitle = current
    ? "仅影响继承全局的新连接。全局故障切换只在同一来源内进行，不会回退到默认出口。"
    : "全局出口适用于未分组且没有个人指定的参与者。可在分组管理或参与者页面单独分配。";
  return (
    <>
      <section className="card lineExit">
        <div className="lineSummary">
          <div className="lineSymbol">
            {current ? <NodeIndexOutlined /> : <CloudServerOutlined />}
          </div>
          <div className="lineSelected">
            <small>
              全局出口
              {current ? " · " + sourceLabel(s, current.source) : " · 默认"}
            </small>
            <div className="lineName">
              <h2 className="break">{current?.name || base}</h2>
              {current && latency(current)}
            </div>
          </div>
          {current && (
            <Popconfirm
              title={"恢复" + base + "？"}
              description={
                "继承全局的新连接将使用" +
                (s.network.proxy || "服务器自身网络") +
                "，不再经过 VMess。"
              }
              okText="确认恢复"
              onConfirm={() => apply("restore")}
            >
              <Button disabled={pending}>恢复{base}</Button>
            </Popconfirm>
          )}
        </div>
        <p>{subtitle}</p>
        {current?.withdrawn && (
          <Alert
            showIcon
            type="warning"
            title="当前线路已被订阅源下架，暂时保留最后一次配置。解除全部引用后会自动清理。"
          />
        )}
        {current?.error && (
          <Alert type="warning" showIcon title={current.error} />
        )}
        <div className="lineCheck">
          <div>
            <span className="muted">检测地址</span>
            <span className="break">{cfg.probeURL}</span>
          </div>
          <div>
            <span className="muted">自动切换</span>
            <span
              className={cfg.auto && current && s.running ? "lineSuccess" : ""}
            >
              {!cfg.auto
                ? "已关闭"
                : !current
                  ? "等待启用线路"
                  : !s.running
                    ? "等待启动接收"
                    : "每分钟检测"}
            </span>
          </div>
          <Button
            icon={<SettingOutlined />}
            onClick={() => {
              setAuto(cfg.auto);
              setURL(cfg.probeURL);
              setModal("settings");
            }}
          >
            测速设置
          </Button>
        </div>
      </section>

      <section className="card lineList">
        <div className="bar">
          <h2>
            VMess 线路 <small>({count})</small>
          </h2>
          <div className="space" />
          {count > 0 && (
            <Input
              className="search"
              allowClear
              placeholder="搜索线路名称"
              prefix={<SearchOutlined />}
              value={filter}
              onChange={(e) => setFilter(e.target.value)}
            />
          )}
          <Button
            icon={<ThunderboltOutlined />}
            disabled={!count || pending || cfg.busy}
            loading={cfg.busy}
            onClick={() => apply("test")}
          >
            {cfg.busy ? "测速中" : "全部测速"}
          </Button>
          <Button
            icon={<ImportOutlined />}
            type="primary"
            onClick={() => setModal("import")}
          >
            批量导入
          </Button>
        </div>
        {report && (
          <Alert
            type={report.errors.length ? "warning" : "success"}
            showIcon
            title={summary}
            description={
              report.errors.length ? (
                <div className="lineErrors">
                  {report.errors.map((err) => (
                    <div key={err}>{err}</div>
                  ))}
                </div>
              ) : undefined
            }
            closable={{ onClose: () => setReport(undefined) }}
          />
        )}
        {!count ? (
          <Empty
            image={Empty.PRESENTED_IMAGE_SIMPLE}
            description="暂无线路，请到订阅管理添加来源，或批量导入 vmess:// 链接。"
          />
        ) : (
          <>
            <div className="lineStats">
              <Select
                id="line-source"
                aria-label="筛选来源"
                style={{ width: 180 }}
                value={selectedSource}
                onChange={setSource}
                options={[
                  { value: "*", label: "全部来源" },
                  { value: "", label: "手动导入" },
                  ...cfg.subscriptions.map((f) => ({
                    value: f.id,
                    label: f.name,
                  })),
                ]}
              />
              <a href="#subscriptions">订阅管理</a>
              <span>通过 {good}</span>
              <span>未通过 {bad}</span>
              <span>未测 {rows.length - good - bad}</span>
            </div>
            <div className="lineDesktop">
              <Table<Line>
                columns={columns}
                rowKey="id"
                dataSource={rows}
                rowClassName={(l) =>
                  l.id === current?.id ? "selectedLine" : ""
                }
                pagination={{
                  pageSize: 15,
                  hideOnSinglePage: true,
                  showSizeChanger: false,
                }}
              />
            </div>
            <div className="lineCompact">
              {!rows.length && (
                <Empty
                  image={Empty.PRESENTED_IMAGE_SIMPLE}
                  description="没有匹配的线路"
                />
              )}
              {rows.map((l) => (
                <article key={l.id}>
                  {identity(l)}
                  <div className="lineMobileInfo">
                    <span>{protocol(l)}</span>
                    <span>连接 {ms(l.connect)}</span>
                    <span>端到端 {latency(l)}</span>
                  </div>
                  {l.error && <small>{l.error}</small>}
                  <div className="lineMobileInfo">
                    <small>{l.at ? time(l.at) : ""}</small>
                    {actions(l)}
                  </div>
                </article>
              ))}
            </div>
            <small className="lineFoot">
              连接耗时包含节点握手，端到端耗时计至 HTTPS
              检测站点返回响应头。测速不会切换当前出口。
            </small>
          </>
        )}
      </section>
      <Modal
        open={!!modal}
        title={modal === "import" ? "批量导入 VMess 线路" : "测速与自动切换"}
        width={570}
        okText={modal === "import" ? "导入线路" : "保存设置"}
        okButtonProps={{
          disabled: modal === "import" ? !links.trim() : !url.trim(),
        }}
        confirmLoading={pending}
        onOk={submit}
        onCancel={() => {
          if (!pending) close();
        }}
        destroyOnHidden
      >
        <div className="form">
          {modal === "import" ? (
            <>
              <label>
                分享链接
                <Input.TextArea
                  rows={8}
                  spellCheck={false}
                  autoComplete="off"
                  placeholder={"vmess://…\nvmess://…"}
                  value={links}
                  onChange={(e) => setLinks(e.target.value)}
                />
                <small>
                  每行一条，单次最多 200 条。支持 v2rayN 导出的 TCP 和 WebSocket
                  线路，可使用 TLS。
                </small>
              </label>
              <Alert
                type="info"
                showIcon
                title="仅导入可信线路"
                description="链接将加密保存。导入不会更改出口或发起测速，线路名称会出现在活动日志中。"
              />
            </>
          ) : (
            <>
              <label>
                HTTPS 检测地址
                <Input
                  value={url}
                  onChange={(e) => setURL(e.target.value)}
                  placeholder="https://example.com/health"
                />
                <small>
                  建议填写所有线路都能访问的自有检测页，不含账号、查询参数或片段。修改后会清空旧测速结果。
                </small>
              </label>
              <div className="row">
                <strong>全局自动故障切换</strong>
                <div className="space" />
                <Switch
                  checked={automatic}
                  onChange={setAuto}
                  aria-label="自动故障切换"
                />
              </div>
              <small>
                接收期间每分钟检测全局出口，失败时只切换到同一来源内检测通过的线路。全部失败时保留当前出口。分组和个人按各自的备用列表独立切换。
              </small>
            </>
          )}
          {warning && <Alert type="error" title={warning} showIcon />}
        </div>
      </Modal>
    </>
  );
}
