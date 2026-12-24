export type Rule = {
  host: string;
  port: number;
  action: "relay" | "block" | "direct";
};
export type Policy = { version: string; rules: Rule[] };
export type Peer = {
  id: number;
  name: string;
  username: string;
  enabled: boolean;
  targets: Record<string, string>;
};
export type Device = {
  participantId: number;
  participant: string;
  nickname?: string;
  system?: string;
  session: string;
  lastSeen: number;
  ip: string;
  version: string;
};
export type Activity = {
  at: number;
  kind: string;
  peer: string;
  detail: string;
  up: number;
  down: number;
};
export type Network = {
  listen: string;
  address: string;
  forward: string;
  proxy: string;
};
export type Line = {
  id: string;
  subscribed: boolean;
  source: string;
  referenced: boolean;
  withdrawn: boolean;
  name: string;
  tls: boolean;
  transport: "tcp" | "ws";
  testing: boolean;
  at: number;
  connect: number;
  latency: number;
  error: string;
};
export type Feed = {
  id: string;
  name: string;
  configured: boolean;
  hours: number;
  busy: boolean;
  lastAttempt: number;
  lastSuccess: number;
  nextAt: number;
  skipped: number;
  error: string;
};
export type Plan = {
  primary: string;
  backups: string[] | null;
  active: string;
};
export type Group = { id: string; name: string; plan: Plan };
export type Route = {
  groupId: string;
  plan: Plan;
  origin: string;
  exit: string;
  effectiveId: string;
  live: Record<string, number> | null;
};
export type Status = {
  groups: Group[];
  routing: Record<number, Route>;
  lines: {
    subscriptions: Feed[];
    nodes: Line[];
    selected: string;
    probeURL: string;
    auto: boolean;
    busy: boolean;
  };
  running: boolean;
  fault: string;
  started: number;
  now: number;
  lan: string;
  network: Network;
  entrance: string;
  fingerprint: string;
  expires: number;
  custom: boolean;
  peers: Peer[];
  devices: Device[];
  version: string;
  ruleCount: number;
  active: number;
  opened: number;
  failed: number;
  up: number;
  down: number;
};
export function sourceLabel(s: Status, source: string) {
  return s.lines.subscriptions.find((f) => f.id === source)?.name || "手动导入";
}
export function lineLabel(s: Status, id: string) {
  const l = s.lines.nodes.find((l) => l.id === id);
  return l
    ? sourceLabel(s, l.source) +
        " / " +
        l.name +
        (l.withdrawn ? "（已下架）" : "")
    : "无可用线路";
}
export function activeLine(s: Status) {
  return s.lines.nodes.find((l) => l.id === s.lines.selected);
}
export function exitLabel(s: Status) {
  const line = activeLine(s);
  return line ? lineLabel(s, line.id) : s.network.proxy || "系统网络";
}
export type Sample = {
  at: number;
  up: number;
  down: number;
  totalUp: number;
  totalDown: number;
};
export type Session = { setup: boolean; loggedIn: boolean };
export async function api<T>(path: string, body?: unknown): Promise<T> {
  const r = await fetch("/api/" + path, {
    method: body === undefined ? "GET" : "POST",
    headers: { "X-RuleRelay": "1", "Content-Type": "application/json" },
    body: JSON.stringify(body),
    signal: AbortSignal.timeout(12000),
  });
  if (r.status === 401) window.dispatchEvent(new Event("expired"));
  if (!r.ok) throw Error((await r.text()).trim() || "操作失败");
  return r.json();
}
export function download(name: string, body: string) {
  const a = document.createElement("a");
  a.href = URL.createObjectURL(
    new Blob([body], { type: "application/octet-stream" }),
  );
  a.download = name;
  a.click();
  setTimeout(() => URL.revokeObjectURL(a.href), 2000);
}
export const preset = (s: Status) =>
  download("receiver.txt", s.entrance + "\r\n" + s.fingerprint + "\r\n");
export const time = (n: number) =>
  new Date(n * 1000).toLocaleTimeString("zh-CN", { hour12: false });
export const date = (n: number) =>
  new Date(n * 1000).toLocaleDateString("zh-CN");
export const bytes = (n: number) => {
  const k = Math.min(4, Math.floor(Math.log(Math.max(n, 1)) / Math.log(1024)));
  return (
    (n / 1024 ** k).toFixed(k ? 1 : 0) + " " + ["B", "KB", "MB", "GB", "TB"][k]
  );
};
export const online = (s: Status, d: Device) =>
  s.running && s.now - d.lastSeen <= 45;
export const duration = (t: number) =>
  t > 86400
    ? Math.floor(t / 86400) + " 天 " + Math.floor((t % 86400) / 3600) + " 小时"
    : t >= 3600
      ? Math.floor(t / 3600) + " 小时 " + Math.floor((t % 3600) / 60) + " 分钟"
      : t > 60
        ? Math.floor(t / 60) + " 分钟"
        : Math.max(0, t) + " 秒";
export const types: Record<string, string> = {
  system: "服务",
  admin: "管理",
  login: "登录",
  rules: "规则",
  denied: "拒绝",
  opened: "已连接",
  failed: "失败",
  closed: "已结束",
  error: "异常",
};
export type Props = { s: Status; refresh: () => Promise<void> };
