import { useEffect, useState, useCallback, useRef } from "react";
import { createRoot } from "react-dom/client";
import {
  Alert,
  App,
  Button,
  ConfigProvider,
  Input,
  Popconfirm,
  Spin,
  Tooltip,
} from "antd";
import zhCN from "antd/locale/zh_CN";
import {
  AppstoreOutlined,
  TeamOutlined,
  ApartmentOutlined,
  LinkOutlined,
  BranchesOutlined,
  NodeIndexOutlined,
  FileTextOutlined,
  ApiOutlined,
  SafetyOutlined,
  LogoutOutlined,
  ReloadOutlined,
  PoweroffOutlined,
  PlayCircleOutlined,
  RightOutlined,
  LockOutlined,
  MenuOutlined,
  CloseOutlined,
} from "@ant-design/icons";
import {
  api,
  time,
  type Status,
  type Activity,
  type Sample,
  type Session,
} from "./api";
import { Overview, Logs } from "./Overview";
import { People } from "./People";
import { Rules } from "./Rules";
import { Lines } from "./Lines";
import { Groups } from "./Routing";
import { Subscriptions } from "./Subscription";
import { NetworkSettings, Security } from "./Settings";
import "./style.css";

const navigation = [
  ["home", "服务概览", <AppstoreOutlined />],
  ["peers", "参与者", <TeamOutlined />],
  ["groups", "分组管理", <ApartmentOutlined />],
  ["rules", "分流规则", <BranchesOutlined />],
  ["subscriptions", "订阅管理", <LinkOutlined />],
  ["lines", "线路管理", <NodeIndexOutlined />],
  ["logs", "活动日志", <FileTextOutlined />],
  ["network", "网络设置", <ApiOutlined />],
  ["security", "管理安全", <SafetyOutlined />],
] as const;
const page = () =>
  navigation.find((n) => n[0] === location.hash.slice(1)) ?? navigation[0];
function Logo() {
  return (
    <div className="logo">
      <svg viewBox="0 0 36 36" width="35" height="35" aria-hidden>
        <rect width="36" height="36" rx="10" fill="#2154dc" />
        <path
          d="M8 13h19l-5-5M28 23H9l5 5"
          fill="none"
          stroke="white"
          strokeWidth="2.6"
          strokeLinecap="round"
          strokeLinejoin="round"
        />
        <circle cx="9" cy="13" r="2" fill="#aff1ff" />
        <circle cx="27" cy="23" r="2" fill="#aff1ff" />
      </svg>
      RuleRelay
    </div>
  );
}

function Login({ setup, done }: { setup: boolean; done: () => void }) {
  const [password, setPass] = useState(""),
    [code, setCode] = useState(""),
    [error, setError] = useState(""),
    [busy, setBusy] = useState(false);
  return (
    <div className="gate">
      <section className="gateBox">
        <div className="splash">
          <Logo />
          <svg viewBox="0 0 380 300" aria-hidden="true">
            <defs>
              <pattern
                id="dots"
                width="14"
                height="14"
                patternUnits="userSpaceOnUse"
              >
                <circle cx="3" cy="3" r="1" fill="#98bdff" opacity=".5" />
              </pattern>
            </defs>
            <rect width="380" height="300" fill="url(#dots)" />
            {[55, 150, 245].map((y, i) => (
              <g key={i}>
                <path
                  d={
                    `M0 ` +
                    y +
                    " H60 Q80 " +
                    y +
                    " 96 " +
                    (y + (1 - i) * 22) +
                    " L141 141 Q150 150 175 150 H235 Q252 150 265 " +
                    (150 + (i - 1) * 17) +
                    " L304 " +
                    (y + (1 - i) * 13) +
                    " Q315 " +
                    y +
                    " 330 " +
                    y +
                    " H380"
                  }
                  fill="none"
                  stroke="#8acaff"
                  strokeWidth="2"
                />
                <circle cx={i === 1 ? 61 : 39} cy={y} r="5" fill="#bde6ff" />
                <circle cx={340} cy={y} r="5" fill="#7af1da" />
              </g>
            ))}
            <rect
              x="147"
              y="107"
              width="86"
              height="86"
              rx="24"
              fill="#7bb0ff"
              opacity=".32"
            />
            <rect x="157" y="117" width="66" height="66" rx="17" fill="white" />
            <path
              d="M172 141h36l-8-8M208 159h-36l8 8"
              stroke="#2253da"
              strokeWidth="4"
              strokeLinecap="round"
              strokeLinejoin="round"
              fill="none"
            />
          </svg>
          <div>接收端管理中心</div>
        </div>
        <form
          onSubmit={async (e) => {
            e.preventDefault();
            setBusy(true);
            try {
              await api("login", { code, password });
              done();
            } catch (e) {
              setError(String((e as Error).message));
            } finally {
              setBusy(false);
            }
          }}
        >
          <h1>{setup ? "初始化接收端" : "管理员登录"}</h1>
          <p>
            {setup
              ? "从接收端数据目录的 setup.txt 读取一次性初始化码。"
              : "输入管理员密码，进入接收端管理中心。"}
          </p>
          {error && <Alert type="error" title={error} showIcon />}
          {setup && (
            <label>
              初始化码
              <Input
                autoComplete="off"
                value={code}
                onChange={(e) => setCode(e.target.value.trim())}
                required
              />
            </label>
          )}
          <label>
            {setup ? "设置管理员密码" : "管理员密码"}
            <Input
              type="password"
              prefix={<LockOutlined />}
              placeholder={setup ? "至少 10 个字符" : "输入管理员密码"}
              autoComplete={setup ? "new-password" : "current-password"}
              value={password}
              onChange={(e) => setPass(e.target.value)}
              required
            />
          </label>
          <Button
            type="primary"
            size="large"
            htmlType="submit"
            block
            loading={busy}
          >
            {setup ? "创建密码并进入" : "登录"}
          </Button>
        </form>
      </section>
    </div>
  );
}
function Console({ logout }: { logout: () => void }) {
  const { message } = App.useApp();
  const [nav, setNav] = useState(page),
    [state, setState] = useState<Status>(),
    [events, setEvents] = useState<Activity[]>([]),
    [samples, setSamples] = useState<Sample[]>([]),
    [error, setError] = useState(""),
    [busy, setBusy] = useState(false),
    [menu, setMenu] = useState(false);
  const counter = useRef(0);
  const refresh = useCallback(async () => {
    const id = ++counter.current;
    try {
      const [s, list] = await Promise.all([
        api<Status>("status"),
        api<Activity[]>("events"),
      ]);
      if (counter.current !== id) return;
      setError("");
      setState(s);
      setEvents(list);
      setSamples((prev) => {
        const last = prev.at(-1),
          dt = last ? s.now - last.at : 0;
        if (last && dt <= 0) return prev;
        const reset =
          !last || dt > 15 || last.totalDown > s.down || last.totalUp > s.up;
        return [
          ...(reset ? [] : prev.filter((p) => s.now - p.at <= 120)),
          {
            at: s.now,
            up: reset ? 0 : (s.up - last.totalUp) / dt,
            down: reset ? 0 : (s.down - last.totalDown) / dt,
            totalUp: s.up,
            totalDown: s.down,
          },
        ];
      });
    } catch (e) {
      setError("暂时无法连接管理服务。" + (e as Error).message);
    }
  }, []);
  useEffect(() => {
    const change = () => {
      setNav(page());
      setMenu(false);
      window.scrollTo(0, 0);
    };
    window.addEventListener("hashchange", change);
    refresh();
    const timer = setInterval(() => {
      if (!document.hidden) refresh();
    }, 3000);
    return () => {
      clearInterval(timer);
      window.removeEventListener("hashchange", change);
    };
  }, [refresh]);
  async function toggle() {
    setBusy(true);
    try {
      await api("run", { running: !state?.running });
      message.success(state?.running ? "已停止接收" : "已启动接收");
    } catch (e) {
      message.error((e as Error).message);
    } finally {
      await refresh();
      setBusy(false);
    }
  }
  const s = state,
    k = nav[0];
  return (
    <div className="layout">
      {menu && <div className="shade" onClick={() => setMenu(false)} />}
      <aside className={menu ? "show" : ""}>
        <Logo />
        <nav>
          {navigation.map(([key, name, icon], i) => (
            <div key={key}>
              {(i === 0 || key === "network") && (
                <small>{i ? "系统" : "工作区"}</small>
              )}
              <a
                href={"#" + key}
                className={k === key ? "selected" : ""}
                onClick={() => setMenu(false)}
              >
                {icon}
                {name}
              </a>
            </div>
          ))}
        </nav>
        <div className="user">
          <div className="avatar">
            <SafetyOutlined />
          </div>
          <div>
            管理员<small>本机管理</small>
          </div>
          <Tooltip title="退出登录">
            <Button
              type="text"
              aria-label="退出登录"
              icon={<LogoutOutlined />}
              onClick={async () => {
                try {
                  await api("logout", {});
                  logout();
                } catch {
                  message.error("退出失败");
                }
              }}
            />
          </Tooltip>
        </div>
      </aside>
      <div className="workspace">
        <header>
          <button
            className="mobile"
            aria-label="打开导航"
            onClick={() => setMenu(!menu)}
          >
            {menu ? <CloseOutlined /> : <MenuOutlined />}
          </button>
          <span className="crumb">
            接收端管理
            <RightOutlined />
          </span>
          <b>{nav[1]}</b>
          <div className="space" />
          <div className="last">
            {s && !error ? "更新于 " + time(s.now) : "连接中"}
          </div>
          <Tooltip title="立即刷新">
            <Button
              type="text"
              aria-label="立即刷新"
              icon={<ReloadOutlined />}
              onClick={refresh}
            />
          </Tooltip>
        </header>
        <main>
          {error && <Alert showIcon type="error" title={error} />}
          {!s ? (
            <Spin />
          ) : (
            <>
              <div className="title">
                <h1>{nav[1]}</h1>
                <span className={"status " + (s.running ? "on" : "")}>
                  <i />
                  {s.running ? "接收中" : "已停止"}
                </span>
                <div className="space" />
                {s.running ? (
                  <Popconfirm
                    title="停止接收会断开所有转发连接，继续吗？"
                    onConfirm={toggle}
                  >
                    <Button loading={busy} icon={<PoweroffOutlined />}>
                      停止接收
                    </Button>
                  </Popconfirm>
                ) : (
                  <Button
                    loading={busy}
                    type="primary"
                    icon={<PlayCircleOutlined />}
                    onClick={toggle}
                  >
                    启动接收
                  </Button>
                )}
              </div>
              {s.fault && <Alert type="error" showIcon title={s.fault} />}
              {s.expires - s.now < 30 * 86400 && (
                <Alert
                  type="warning"
                  showIcon
                  title="证书即将过期或已经失效，请在网络设置中重新签发并通知客户端。"
                />
              )}
              {k === "home" && (
                <Overview s={s} samples={samples} events={events} />
              )}
              {k === "peers" && <People s={s} refresh={refresh} />}
              {k === "groups" && <Groups s={s} refresh={refresh} />}
              {k === "subscriptions" && (
                <Subscriptions s={s} refresh={refresh} />
              )}
              {k === "lines" && <Lines s={s} refresh={refresh} />}
              <div hidden={k !== "rules"} className="rulesPage">
                <Rules s={s} refresh={refresh} />
              </div>
              {k === "logs" && <Logs events={events} />}
              {k === "network" && <NetworkSettings s={s} refresh={refresh} />}
              {k === "security" && <Security />}
            </>
          )}
        </main>
      </div>
    </div>
  );
}
function Root() {
  const [session, set] = useState<Session>(),
    [failed, fail] = useState(false);
  useEffect(() => {
    const expire = () => set({ loggedIn: false, setup: false });
    window.addEventListener("expired", expire);
    api<Session>("session")
      .then(set)
      .catch(() => fail(true));
    return () => window.removeEventListener("expired", expire);
  }, []);
  if (failed)
    return (
      <div className="gate">
        <Button onClick={() => location.reload()}>连接失败，重试</Button>
      </div>
    );
  if (!session)
    return (
      <div className="gate">
        <Spin />
      </div>
    );
  return session.loggedIn ? (
    <Console logout={() => set({ setup: false, loggedIn: false })} />
  ) : (
    <Login
      setup={session.setup}
      done={() => set({ setup: false, loggedIn: true })}
    />
  );
}
createRoot(document.getElementById("root")!).render(
  <ConfigProvider
    locale={zhCN}
    theme={{
      token: {
        colorPrimary: "#2256db",
        colorText: "#18243c",
        colorTextSecondary: "#64738a",
        colorBorder: "#d8dfeb",
        colorBgLayout: "#f5f7fc",
        borderRadius: 8,
        controlHeight: 36,
        fontFamily: "Inter, Segoe UI, Microsoft YaHei UI, sans-serif",
      },
      components: {
        Table: {
          headerBg: "#f7f9fc",
          headerColor: "#53637a",
          cellPaddingBlock: 13,
        },
        Button: { primaryShadow: "none" },
      },
    }}
  >
    <App>
      <Root />
    </App>
  </ConfigProvider>,
);
