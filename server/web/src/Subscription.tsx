import { useState } from "react";
import {
  Alert,
  App,
  Button,
  Input,
  Modal,
  Popconfirm,
  Select,
  Tag,
} from "antd";
import { LinkOutlined, PlusOutlined, SyncOutlined } from "@ant-design/icons";
import { type Feed, api, date, time, type Props } from "./api";

const intervalLabel = (hours: number) =>
  hours ? "每 " + hours + " 小时" : "仅手动";
const intervals = [1, 6, 12, 24, 0].map((value) => ({
  value,
  label: intervalLabel(value),
}));
function stamp(value: number) {
  return value ? date(value) + " " + time(value).slice(0, 5) : "暂无";
}

const blank: Feed = {
  configured: false,
  id: "",
  name: "",
  hours: 6,
  busy: false,
  lastAttempt: 0,
  lastSuccess: 0,
  nextAt: 0,
  error: "",
  skipped: 0,
};
export function Subscriptions(props: Props) {
  const feeds = props.s.lines.subscriptions;
  return (
    <>
      <Subscription {...props} sub={blank} />
      {feeds.map((sub) => (
        <Subscription key={sub.id} {...props} sub={sub} />
      ))}
    </>
  );
}

function Subscription({ s, refresh, sub }: Props & { sub: Feed }) {
  const { message } = App.useApp();
  const [name, setName] = useState("");
  const count = s.lines.nodes.filter(
    (l) => l.source === sub.id && !l.withdrawn,
  ).length;
  const selected = s.lines.nodes.some(
    (l) => l.source === sub.id && l.referenced,
  );
  const [open, show] = useState(false);
  const [url, setUrl] = useState("");
  const [hours, setHours] = useState(6);
  const [saving, save] = useState(false);
  const [error, setError] = useState("");
  const busy = saving || sub.busy;
  function close() {
    setUrl("");
    setError("");
    show(false);
  }
  async function request(action: "save" | "refresh" | "delete") {
    if (busy) return;
    save(true);
    setError("");
    try {
      const settings = action === "save";
      await api(
        "lines/subscription" + (settings ? "" : "/" + action),
        settings
          ? {
              id: sub.id,
              name: name.trim(),
              create: !sub.configured,
              url: url.trim(),
              hours,
            }
          : { id: sub.id },
      );
      if (action === "delete") message.success("订阅及其线路已移除");
      else if (settings && !url.trim()) message.success("更新频率已保存");
      else message.success("已开始更新订阅");
      close();
      await refresh();
    } catch (e) {
      if (open) setError((e as Error).message);
      else message.error((e as Error).message);
    } finally {
      save(false);
    }
  }

  return (
    <section className="card subscription">
      <div className="subHead">
        <div className="subCopy">
          <div className="lineName">
            <h2 className="break">
              <LinkOutlined /> {sub.configured ? sub.name : "订阅来源"}
            </h2>
            {sub.configured && (
              <>
                <Tag
                  color={sub.busy ? "processing" : sub.error ? "error" : "blue"}
                >
                  {sub.busy
                    ? "正在更新"
                    : sub.error
                      ? "更新失败"
                      : intervalLabel(sub.hours)}
                </Tag>
                <span className="muted">{count} 条订阅线路</span>
              </>
            )}
          </div>
          {sub.configured ? (
            <div className="subMeta">
              <span>上次成功 {stamp(sub.lastSuccess)}</span>
              {sub.nextAt > 0 && !sub.busy && (
                <span>下次更新 {stamp(sub.nextAt)}</span>
              )}
              {sub.skipped > 0 && !sub.error && (
                <span>已跳过 {sub.skipped} 条重复或不兼容记录</span>
              )}
            </div>
          ) : (
            <p>
              已添加 {s.lines.subscriptions.length}{" "}
              个订阅。每个来源独立更新，手动线路单独维护。
              <a href="#lines">前往线路管理</a>
            </p>
          )}
        </div>
        <div className="row">
          {sub.configured && (
            <Button
              loading={sub.busy}
              disabled={saving}
              icon={<SyncOutlined />}
              onClick={() => request("refresh")}
            >
              立即更新
            </Button>
          )}
          <Button
            disabled={busy}
            icon={sub.configured ? undefined : <PlusOutlined />}
            onClick={() => {
              setHours(sub.hours);
              setName(sub.name || "订阅 " + (s.lines.subscriptions.length + 1));
              show(true);
            }}
          >
            {sub.configured ? "订阅设置" : "添加订阅"}
          </Button>
        </div>
      </div>
      {sub.error && !sub.busy && (
        <Alert
          type="warning"
          showIcon
          title={sub.error + "。现有线路保持不变。"}
          description={
            "上次尝试 " +
            stamp(sub.lastAttempt) +
            " · " +
            intervalLabel(sub.hours)
          }
        />
      )}
      <Modal
        open={open}
        destroyOnHidden
        width={538}
        title={sub.configured ? "订阅设置" : "添加线路订阅"}
        onCancel={() => {
          if (!saving) close();
        }}
        okText={sub.configured && !url.trim() ? "保存设置" : "保存并更新"}
        okButtonProps={{
          disabled:
            sub.busy || !name.trim() || (!sub.configured && !url.trim()),
        }}
        onOk={() => request("save")}
        confirmLoading={saving}
      >
        <form
          className="form"
          autoComplete="off"
          onSubmit={(e) => {
            e.preventDefault();
            if (name.trim() && (sub.configured || url.trim())) request("save");
          }}
        >
          <label>
            订阅名称
            <Input
              placeholder="例如 研发专网"
              value={name}
              maxLength={48}
              onChange={(e) => setName(e.target.value)}
            />
          </label>
          <label>
            HTTPS 订阅地址
            <Input
              type="password"
              autoComplete="new-password"
              spellCheck={false}
              value={url}
              placeholder={
                sub.configured
                  ? "已加密保存，留空沿用原地址"
                  : "粘贴完整的 https:// 订阅地址"
              }
              onChange={(e) => setUrl(e.target.value)}
            />
            <small>
              支持含令牌的公网 HTTPS
              地址。接收端直接访问订阅站点，请填写无需跳转的最终地址。保存后不再显示。
            </small>
          </label>
          <div className="subInterval">
            <label htmlFor="subscription-hours">更新频率</label>
            <Select
              id="subscription-hours"
              value={hours}
              options={intervals}
              onChange={setHours}
            />
            <small>
              添加或更换地址时立即更新一次。关闭浏览器后仍按所选频率更新。
            </small>
          </div>
          <Alert
            type="info"
            showIcon
            title="仅使用可信来源"
            description="支持逐行分享链接和整体 Base64 编码的列表。自动同步公网 VMess 节点，手动线路优先保留。更新失败时继续使用原线路。"
          />
          {sub.configured && (
            <div className="subRemove">
              <Popconfirm
                title="移除此订阅及其线路？"
                description="其他订阅和手动线路会继续保留。"
                okText="确认移除"
                onConfirm={() => request("delete")}
                disabled={selected || busy}
              >
                <Button type="text" danger disabled={selected || busy}>
                  移除订阅
                </Button>
              </Popconfirm>
              {selected && (
                <small>
                  全局、分组或个人正在引用此订阅。请先解除主备线路引用，或选择「仅手动」暂停更新。
                </small>
              )}
            </div>
          )}
          {error && <Alert type="error" showIcon title={error} />}
        </form>
      </Modal>
    </section>
  );
}
