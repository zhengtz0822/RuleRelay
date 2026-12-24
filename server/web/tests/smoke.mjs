import http from "node:http";
// Windows integration check. Only binds ephemeral loopback ports, never creates a TUN.
import { chromium } from "@playwright/test";
import { spawn, spawnSync } from "node:child_process";
import { createServer } from "node:net";
import { mkdtempSync, readFileSync, writeFileSync, existsSync } from "node:fs";
import { randomBytes } from "node:crypto";
import { resolve, join } from "node:path";
import { setTimeout as delay } from "node:timers/promises";
import assert from "node:assert/strict";
import { fileURLToPath } from "node:url";

const root = fileURLToPath(new URL("../../../", import.meta.url));
const output = resolve(root, "dist/standalone");
const temp = mkdtempSync(resolve(root, "dist/smoke-"));
const data = join(temp, "data");
const demoPayload = randomBytes(128 * 1024);
const origin = http.createServer((req, res) => {
  res.setHeader("Connection", "close");
  res.end(demoPayload);
});
await new Promise((r) => origin.listen(0, "127.0.0.1", r));
async function checkRelay(endpoint) {
  const reply = await new Promise((resolve, reject) => {
    const req = http.get(
      {
        hostname: "127.0.0.1",
        port: Number(endpoint.split(":").pop()),
        path: "http://checks.example.test/ping",
        headers: { Host: "checks.example.test" },
        timeout: 4000,
        agent: false,
      },
      (res) => {
        const chunks = [];
        res.on("data", (b) => chunks.push(b));
        res.on("end", () => resolve(Buffer.concat(chunks)));
      },
    );
    req.on("timeout", () => req.destroy(new Error("relay timeout")));
    req.on("error", reject);
  });
  assert(reply.equals(demoPayload), "relay payload mismatch");
}

const address = async () => {
  const server = createServer();
  await new Promise((r) => server.listen(0, "127.0.0.1", r));
  const addr = "127.0.0.1:" + server.address().port;
  await new Promise((r) => server.close(r));
  return addr;
};
const admin = await address(),
  entry = await address(),
  local = await address();
const password = randomBytes(12).toString("hex"),
  person = randomBytes(12).toString("hex");
const server = spawn(
  resolve(output, "RuleRelay-Receiver-Windows-x64/RuleRelay.Receiver.exe"),
  ["-data", data, "-admin", admin],
  { windowsHide: true, stdio: ["ignore", "ignore", "pipe"] },
);
server.stderr.on("data", (s) => process.stderr.write(s));
let browser, client, page, desktop;
const errors = [];
try {
  for (let i = 0; i < 100 && !existsSync(join(data, "setup.txt")); i++)
    await delay(100);
  const code = readFileSync(join(data, "setup.txt"), "utf8");
  browser = await chromium.launch({ channel: "chrome", headless: true });
  page = await browser.newPage({ viewport: { width: 1440, height: 935 } });
  page.setDefaultTimeout(7000);
  page.on("pageerror", (e) => errors.push(e.message));
  page.on("console", (m) => {
    if (["error", "warning"].includes(m.type()))
      errors.push(m.text().slice(0, 180));
  });
  const shot = async (name) => {
    await delay(400);
    await page.screenshot({
      path: resolve(root, "dist/preview-" + name + ".png"),
      fullPage: true,
    });
  };
  const click = async (label) =>
    page.getByText(label, { exact: true }).first().click();
  const button = (label) =>
    page.getByRole("button", { name: label }).first().click();
  const api = async (path, body) => {
    const r = await page.request.fetch("http://" + admin + "/api/" + path, {
      method: body ? "POST" : "GET",
      headers: { "X-RuleRelay": "1", "Content-Type": "application/json" },
      data: body,
    });
    assert(r.ok(), path + " " + r.status());
    return r.json();
  };
  await page.goto("http://" + admin);
  await page.locator("form input").first().waitFor();
  await shot("login");
  await page.locator("form input").first().fill(code);
  await page.locator("form input").last().fill(password);
  await button("创建密码并进入");
  await page.locator("main h1").waitFor();
  await api("network", {
    listen: entry,
    address: "receiver.test:9443",
    forward: entry,
    proxy: "",
  });
  await page.reload();
  await click("参与者");
  await button("新增参与者");
  const dialog = page.getByRole("dialog");
  await dialog.locator("input").nth(0).fill("测试设备");
  await dialog.locator("input").nth(1).fill("demo");
  await dialog.locator("input").nth(2).fill(person);
  await dialog.locator(".ant-modal-footer button").last().click();
  await page.getByText("测试设备", { exact: true }).first().waitFor();
  await button("启动接收");
  await page.locator(".title .on").waitFor();
  const info = await api("status"),
    inv = await api("invite", { id: 1 });
  assert.equal(info.peers[0].username, "demo");
  await api("peer", {
    op: "save",
    ...info.peers[0],
    targets: { "checks.example.test:80": "127.0.0.1:" + origin.address().port },
  });
  const check = spawnSync(
    "dotnet",
    [
      resolve(
        root,
        "tests/desktop/bin/Release/net10.0-windows/ClientCheck.dll",
      ),
    ],
    {
      windowsHide: true,
      encoding: "utf8",
      input: JSON.stringify({
        Invitation: inv.link,
        Fingerprint: info.fingerprint,
        Username: "demo",
        Password: person,
        Directory: join(temp, "desktop"),
      }),
    },
  );
  if (check.status !== 0) throw Error(check.stderr.slice(-1000));
  const token = check.stdout.trim();
  assert(/^[0-9a-f]{64}$/.test(token));
  console.log("Desktop account login, DPAPI and invitation passed");
  const ca = join(temp, "public.pem"),
    cfg = join(temp, "client.json");
  writeFileSync(ca, inv.file.certificate);
  writeFileSync(
    cfg,
    JSON.stringify({
      listen: local,
      relay: {
        address: entry,
        serverName: "receiver.test",
        tokenEnv: "RR_LOGIN_TEST",
        caFile: ca,
      },
      rules: inv.file.rules,
      presence: { nickname: "联调客户端" },
      defaultAction: "direct",
      syncRules: true,
    }),
  );
  client = spawn(
    resolve(output, "RuleRelay-Client-Windows-x64/rule-relay.exe"),
    ["client", "-watch-parent", "-config", cfg],
    { windowsHide: true, env: { ...process.env, RR_LOGIN_TEST: token } },
  );
  client.stderr.on("data", (b) => process.stderr.write(b));
  let reports = "";
  client.stdout.on("data", (b) => {
    reports += b.toString();
  });
  const desktopData = join(temp, "desktop");
  const settingsFile = join(desktopData, "client-settings.json");
  const prefs = JSON.parse(readFileSync(settingsFile, "utf8"));
  Object.assign(prefs.client, {
    listen: await address(),
    useTun: false,
    address: entry,
    certificate: ca,
    tlsServerName: "receiver.test",
    nickname: "桌面联调",
  });
  writeFileSync(settingsFile, JSON.stringify(prefs));
  desktop = spawn(
    resolve(output, "RuleRelay-Client-Windows-x64/RuleRelay.Desktop.exe"),
    ["--start-client"],
    {
      windowsHide: true,
      env: { ...process.env, RULE_RELAY_DESKTOP_DATA_DIR: desktopData },
    },
  );
  for (let i = 0; i < 25; i++) {
    if ((await api("status")).devices.length === 2) break;
    await delay(400);
  }
  assert.equal((await api("status")).devices.length, 2, "WPF startup");
  await click("分流规则");
  await button("新增规则");
  await dialog
    .getByPlaceholder("例如 lab.test 或 *.lab.test")
    .fill("checks.example.test");
  await button("保存到草稿");
  await button("发布并同步");
  await page
    .getByText(/已发布，在线客户端/)
    .first()
    .waitFor();
  await shot("rules");
  let latest;
  for (let i = 0; i < 25; i++) {
    latest = await api("status");
    if (
      latest.devices.length === 2 &&
      latest.devices.every((d) => d.version === latest.version)
    )
      break;
    await delay(1000);
  }
  assert.equal(latest.ruleCount, 229);
  assert.notEqual(latest.version, info.version);
  assert(latest.devices.some((d) => d.version === latest.version));
  assert(reports.includes("checks.example.test"));
  await delay(500);
  assert.equal(
    JSON.parse(readFileSync(settingsFile, "utf8")).client.snapshot.length,
    229,
  );
  assert.equal(
    latest.devices.filter((d) => d.version === latest.version).length,
    2,
  );
  console.log(
    "Actual online synchronization and version acknowledgement passed",
  );
  await click("参与者");
  await page
    .getByText(/已同步 ·/)
    .first()
    .waitFor();
  await checkRelay(local);
  await checkRelay(prefs.client.listen);
  const forwarded = await api("status");
  assert.equal(forwarded.opened, 2);
  assert(forwarded.down >= demoPayload.length * 2);
  console.log(
    "New target forwarded by both running clients with byte-for-byte verification",
  );
  await delay(3600);
  await shot("people");
  await click("服务概览");
  await shot("overview");
  for (const key of ["网络设置", "管理安全", "活动日志", "服务概览"]) {
    await click(key);
    await page
      .locator("main h1")
      .getByText(key, { exact: true })
      .or(page.locator("main h1").filter({ hasText: key }))
      .first()
      .waitFor();
  }
  await page.setViewportSize({ width: 390, height: 844 });
  await shot("mobile");
  assert(
    await page.evaluate(
      () => document.documentElement.scrollWidth <= innerWidth,
    ),
  );
  assert.deepEqual(errors, []);
  console.log("Web checks passed");
} catch (e) {
  if (page) console.log((await page.locator("body").innerText()).slice(-350));
  throw e;
} finally {
  origin.close();
  desktop?.kill();
  client?.stdin.end();
  await browser?.close();
  server.kill();
}
