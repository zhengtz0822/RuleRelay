import { useEffect, useState } from "react";
import { Alert, App, Button, Input, Popconfirm, Switch } from "antd";
import { api, date, preset, type Props } from "./api";
import { Copy } from "./Overview";

export function NetworkSettings({ s, refresh }: Props) {
  const { message } = App.useApp();
  const [n, set] = useState(s.network),
    [renew, setRenew] = useState(false),
    [custom, setCustom] = useState(false),
    [certificate, cert] = useState(""),
    [key, privateKey] = useState(""),
    [busy, wait] = useState(false);
  useEffect(() => {
    set(s.network);
  }, [s.network.listen, s.network.address, s.network.forward, s.network.proxy]);
  async function save() {
    if (custom && (!certificate || !key)) {
      message.warning("需要同时选择证书和私钥");
      return;
    }
    wait(true);
    try {
      await api("network", {
        ...n,
        renew,
        certificate: custom ? certificate : "",
        key: custom ? key : "",
      });
      message.success("已保存网络设置");
      setRenew(false);
      setCustom(false);
      cert("");
      privateKey("");
      await refresh();
    } catch (e) {
      message.error((e as Error).message);
    } finally {
      wait(false);
    }
  }
  return (
    <>
      {s.running && (
        <Alert
          type="info"
          showIcon
          title="请先停止接收再更改网络。调整规则和参与者无需停止接收。"
        />
      )}
      <section className="card">
        <div className="bar">
          <h2>接收入口</h2>
          <Button onClick={() => preset(s)}>下载 receiver.txt</Button>
        </div>
        <div className="form">
          <div className="columns">
            <label>
              本机监听地址
              <Input
                value={n.listen}
                onChange={(e) => set({ ...n, listen: e.target.value })}
              />
            </label>
            <label>
              对外地址 · 用于 TLS 校验
              <Input
                value={n.address}
                placeholder="留空自动识别"
                onChange={(e) => set({ ...n, address: e.target.value })}
              />
              <small>识别到的局域网 IP　{s.lan || "无"}</small>
            </label>
            <label>
              TCP 中转入口（选填）
              <Input
                value={n.forward}
                placeholder="中转主机:实际转发端口"
                onChange={(e) => set({ ...n, forward: e.target.value })}
              />
              <small>客户端连接中转入口，继续验证原接收端证书。</small>
            </label>
            <label>
              默认出口代理（选填）
              <Input
                value={n.proxy}
                placeholder="留空使用系统网络"
                onChange={(e) => set({ ...n, proxy: e.target.value })}
              />
              <small>
                支持 http:// 和 socks5://。启用 <a href="#lines">VMess 线路</a>{" "}
                后，此项暂停使用，线路故障时也不会自动回退。
              </small>
            </label>
          </div>
        </div>
      </section>
      <section className="card">
        <h2>TLS 证书</h2>
        <p>
          {s.custom ? "自定义证书" : "自动签发"} · {date(s.expires)} 到期
        </p>
        <div className="finger">
          SHA-256　<code>{s.fingerprint}</code>
          <Copy value={s.fingerprint} />
        </div>
        <div className="form">
          <div className="row">
            <Switch checked={renew} disabled={custom} onChange={setRenew} />
            重新签发证书
          </div>
          <div className="row">
            <Switch checked={custom} onChange={setCustom} />
            导入 PEM 证书和私钥
          </div>
          {custom && (
            <div className="columns">
              <label>
                公开证书
                <input
                  type="file"
                  onChange={async (e) =>
                    cert((await e.target.files?.[0]?.text()) ?? "")
                  }
                />
              </label>
              <label>
                私钥
                <input
                  type="file"
                  onChange={async (e) =>
                    privateKey((await e.target.files?.[0]?.text()) ?? "")
                  }
                />
              </label>
            </div>
          )}
          <small>
            更换对外主机或证书后，请重新分发入口文件或邀请。只修改中转入口不会更换证书。
          </small>
          <div>
            <Popconfirm
              title="保存设置后需重新启动接收，继续吗？"
              onConfirm={save}
              disabled={s.running}
            >
              <Button type="primary" loading={busy} disabled={s.running}>
                保存网络设置
              </Button>
            </Popconfirm>
          </div>
        </div>
      </section>
    </>
  );
}
export function Security() {
  const { message } = App.useApp();
  const [password, old] = useState(""),
    [newPassword, next] = useState(""),
    [repeat, again] = useState("");
  return (
    <section className="card">
      <h2>更改管理员密码</h2>
      <p>管理页只在本机开放。更新密码会让其他管理员会话失效。</p>
      <form
        className="form narrow"
        onSubmit={async (e) => {
          e.preventDefault();
          if (repeat !== newPassword)
            return message.error("两次输入的密码不一致");
          try {
            await api("password", { password, newPassword });
            old("");
            next("");
            again("");
            message.success("密码已更新");
          } catch (e) {
            message.error((e as Error).message);
          }
        }}
      >
        <label>
          当前密码
          <Input
            autoComplete="current-password"
            type="password"
            required
            value={password}
            onChange={(e) => old(e.target.value)}
          />
        </label>
        <label>
          新密码
          <Input
            autoComplete="new-password"
            type="password"
            required
            value={newPassword}
            onChange={(e) => next(e.target.value)}
            placeholder="至少 10 个字符"
          />
        </label>
        <label>
          再次输入新密码
          <Input
            autoComplete="new-password"
            type="password"
            required
            value={repeat}
            onChange={(e) => again(e.target.value)}
          />
        </label>
        <div>
          <Button type="primary" htmlType="submit">
            更新密码
          </Button>
        </div>
      </form>
    </section>
  );
}
