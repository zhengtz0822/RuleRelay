import { useState } from "react";
import { RouteDisplay, LiveExits } from "./Routing";
import { App, Button, Empty, Input, Select, Table, Tag, Tooltip } from "antd";
import {
  ArrowDownOutlined,
  ArrowUpOutlined,
  ArrowRightOutlined,
  CloudServerOutlined,
  CopyOutlined,
  DownloadOutlined,
  SwapOutlined,
  TeamOutlined,
  SearchOutlined,
  BranchesOutlined,
} from "@ant-design/icons";
import {
  bytes,
  date,
  duration,
  exitLabel,
  online,
  preset,
  time,
  types,
  type Status,
  type Sample,
  type Activity,
  type Device,
} from "./api";

export function Copy({ value }: { value: string }) {
  const { message } = App.useApp();
  return (
    <Tooltip title="复制">
      <Button
        type="text"
        size="small"
        aria-label="复制"
        icon={<CopyOutlined />}
        onClick={async () => {
          try {
            await navigator.clipboard.writeText(value);
            message.success("已复制");
          } catch {
            message.error("复制失败，请手动选择内容");
          }
        }}
      />
    </Tooltip>
  );
}
export function Devices({ s }: { s: Status }) {
  return (
    <section className="card">
      <div className="bar">
        <h2>客户端设备</h2>
        <span className="muted">45 秒无心跳标为离线</span>
      </div>
      <Table<Device>
        rowKey={(d) => d.participantId + "-" + d.session}
        dataSource={s.devices}
        scroll={{ x: 1080 }}
        pagination={{
          pageSize: 6,
          hideOnSinglePage: true,
          showSizeChanger: false,
        }}
        locale={{
          emptyText: (
            <Empty
              image={Empty.PRESENTED_IMAGE_SIMPLE}
              description="等待客户端启动并上报状态"
            />
          ),
        }}
        columns={[
          {
            title: "参与者 / 昵称",
            render: (_, d) => (
              <>
                <b>
                  {s.peers.find((p) => p.id === d.participantId)?.name ??
                    d.participant}
                </b>
                {d.nickname && " / " + d.nickname}
              </>
            ),
          },
          {
            title: "状态",
            render: (_, d) => (
              <span className={"status " + (online(s, d) ? "on" : "")}>
                <i />
                {online(s, d) ? "在线" : "离线"}
              </span>
            ),
          },
          {
            title: "新连接出口",
            render: (_, d) => <RouteDisplay s={s} id={d.participantId} />,
          },
          {
            title: "实际出口 · 按账号",
            render: (_, d) => <LiveExits s={s} id={d.participantId} />,
          },
          { title: "来源 IP", dataIndex: "ip" },
          {
            title: "系统",
            render: (_, d) => d.system || "未分享",
            ellipsis: true,
          },
          {
            title: "规则版本",
            render: (_, d) =>
              d.version ? (
                <Tooltip title={d.version}>
                  <Tag color={d.version === s.version ? "success" : "warning"}>
                    {d.version === s.version ? "已同步" : "待同步"} ·{" "}
                    {d.version.slice(0, 7)}
                  </Tag>
                </Tooltip>
              ) : (
                "未上报"
              ),
          },
          { title: "最后心跳", render: (_, d) => time(d.lastSeen) },
        ]}
      />
    </section>
  );
}
function Traffic({ samples, s }: { samples: Sample[]; s: Status }) {
  const last = samples.at(-1),
    peak = Math.max(1024, ...samples.flatMap((v) => [v.up, v.down]));
  const series = (field: "up" | "down") =>
    samples
      .map(
        (p, i) =>
          (i ? "L" : "M") +
          (600 - 5 * (s.now - p.at)) +
          "," +
          (151 - (143 * p[field]) / peak),
      )
      .join(" ");
  return (
    <section className="card traffic">
      <div className="bar">
        <h2>实时流量</h2>
        <span className="muted">最近 2 分钟</span>
      </div>
      <div className="rates">
        <span>
          <ArrowUpOutlined /> 上传 <b>{bytes(last?.up ?? 0)}/s</b>
        </span>
        <span>
          <ArrowDownOutlined /> 下载 <b>{bytes(last?.down ?? 0)}/s</b>
        </span>
      </div>
      <div className="chart">
        {[1, 0.5, 0].map((n) => (
          <div key={n} style={{ top: (1 - n) * 94 + "%" }}>
            <span>{bytes(n * peak)}/s</span>
          </div>
        ))}
        <svg
          viewBox="0 0 600 160"
          preserveAspectRatio="none"
          width="100%"
          height="100%"
          role="img"
          aria-label="上传和下载速率趋势"
        >
          {(["up", "down"] as const).map((k, i) => (
            <path
              key={k}
              d={series(k)}
              stroke={i ? "#0ca794" : "#2b62eb"}
              strokeWidth="2.4"
              fill="none"
              vectorEffect="non-scaling-stroke"
            />
          ))}
        </svg>
        {s.up + s.down === 0 && (
          <small>{s.running ? "等待转发流量" : "启动接收后显示流量"}</small>
        )}
      </div>
      <div className="axis">
        {[120, 90, 60, 30, 0].map((n) => (
          <span key={n}>{time(s.now - n).slice(3)}</span>
        ))}
      </div>
    </section>
  );
}
export function Overview({
  s,
  samples,
  events,
}: {
  s: Status;
  samples: Sample[];
  events: Activity[];
}) {
  const active = s.devices.filter((d) => online(s, d));
  const metrics = [
    ["在线设备", active.length, s.peers.length + " 位参与者", <TeamOutlined />],
    ["当前连接", s.active, "累计建立 " + s.opened + " 次", <SwapOutlined />],
    [
      "分流规则",
      s.ruleCount,
      active.filter((d) => d.version === s.version).length +
        " / " +
        active.length +
        " 台在线设备已同步",
      <BranchesOutlined />,
    ],
    [
      "累计流量",
      bytes(s.up + s.down),
      "上传 " + bytes(s.up) + " · 下载 " + bytes(s.down),
      <CloudServerOutlined />,
    ],
  ];
  return (
    <>
      <div className="metrics">
        {metrics.map(([label, value, caption, icon], i) => (
          <section className="card metric" key={i}>
            <div className={"symbol c" + i}>{icon}</div>
            <div>{label}</div>
            <strong>{value}</strong>
            <small>{caption}</small>
          </section>
        ))}
      </div>
      <div className="split">
        <Traffic samples={samples} s={s} />
        <section className="card endpoint">
          <div className="bar">
            <h2>客户端连接</h2>
            <a href="#network">
              网络设置 <ArrowRightOutlined />
            </a>
          </div>
          <small>接收入口</small>
          <div className="addr">
            <code>{s.entrance}</code>
            <Copy value={s.entrance} />
          </div>
          <dl>
            <dt>监听地址</dt>
            <dd>{s.network.listen}</dd>
            <dt>全局出口</dt>
            <dd className="break">
              <a href="#lines">{exitLabel(s)}</a>
            </dd>
            <dt>运行时长</dt>
            <dd>{s.running ? duration(s.now - s.started) : "—"}</dd>
          </dl>
          <div className="row">
            <Button type="primary" href="#peers">
              管理参与者
            </Button>
            <Button icon={<DownloadOutlined />} onClick={() => preset(s)}>
              入口文件
            </Button>
          </div>
        </section>
      </div>
      <Devices s={s} />
      <section className="card">
        <div className="bar">
          <h2>近期活动</h2>
          <a href="#logs">
            全部日志 <ArrowRightOutlined />
          </a>
        </div>
        <ActivityList rows={events.slice(0, 5)} compact />
      </section>
    </>
  );
}
function ActivityList({
  rows,
  compact = false,
}: {
  rows: Activity[];
  compact?: boolean;
}) {
  return (
    <Table
      rowKey="key"
      showHeader={!compact}
      pagination={
        compact
          ? false
          : { pageSize: 12, hideOnSinglePage: true, showSizeChanger: false }
      }
      scroll={{ x: 650 }}
      dataSource={rows.map((e, key) => ({ ...e, key }))}
      columns={[
        {
          title: "时间",
          width: compact ? 98 : 172,
          render: (_, r) => (
            <small>
              {!compact && date(r.at) + " "}
              {time(r.at)}
            </small>
          ),
        },
        {
          title: "事件",
          width: 96,
          render: (_, r) => (
            <Tag
              color={
                ["failed", "error", "denied"].includes(r.kind)
                  ? "error"
                  : r.kind === "opened"
                    ? "success"
                    : "blue"
              }
            >
              {types[r.kind]}
            </Tag>
          ),
        },
        { title: "参与者", width: 130, render: (_, r) => r.peer || "—" },
        {
          title: "详情",
          render: (_, r) => (
            <div className="break">
              {r.detail}
              {r.kind === "closed" && (
                <small>
                  {" "}
                  ↑ {bytes(r.up)}　↓ {bytes(r.down)}
                </small>
              )}
            </div>
          ),
        },
      ]}
    />
  );
}
export function Logs({ events }: { events: Activity[] }) {
  const [text, set] = useState(""),
    [kind, filter] = useState("");
  return (
    <section className="card">
      <div className="bar">
        <h2>活动记录</h2>
        <small>最近 300 条</small>
        <div className="space" />
        <Input
          className="search"
          prefix={<SearchOutlined />}
          placeholder="搜索参与者或目标"
          value={text}
          allowClear
          onChange={(e) => set(e.target.value)}
        />
        <Select
          value={kind}
          style={{ width: 124 }}
          onChange={filter}
          options={[
            { label: "所有事件", value: "" },
            ...Object.entries(types).map(([value, label]) => ({
              label,
              value,
            })),
          ]}
        />
      </div>
      <ActivityList
        rows={events.filter(
          (e) =>
            (!kind || kind === e.kind) &&
            (e.peer + e.detail).toLowerCase().includes(text.toLowerCase()),
        )}
      />
    </section>
  );
}
