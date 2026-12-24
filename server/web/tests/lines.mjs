// Run the packaged receiver in a temporary directory. No client, TUN or external node required.
import { chromium } from "@playwright/test";
import { spawn } from "node:child_process";
import { mkdirSync, mkdtempSync, readFileSync } from "node:fs";
import { randomBytes, randomUUID } from "node:crypto";
import { join } from "node:path";
import { fileURLToPath } from "node:url";
import { createInterface } from "node:readline";
import { createServer } from "node:net";
import { setTimeout as delay } from "node:timers/promises";
import assert from "node:assert/strict";

const dist = fileURLToPath(new URL("../../../dist/", import.meta.url));
mkdirSync(join(dist, "build-tmp"), { recursive: true });
const data = mkdtempSync(join(dist, "build-tmp/lines-"));
const server = spawn(
  join(
    dist,
    "standalone/RuleRelay-Receiver-Windows-x64/RuleRelay.Receiver.exe",
  ),
  ["-data", data, "-admin", "127.0.0.1:0"],
  { windowsHide: true, stdio: ["ignore", "ignore", "pipe"] },
);
const node = createServer((socket) => socket.destroy());
let browser, page;
const errors = [];
try {
  await new Promise((resolve) => node.listen(0, "127.0.0.1", resolve));
  let url;
  for await (const line of createInterface({ input: server.stderr })) {
    url = line.match(/http:\/\/127\.0\.0\.1:\d+/)?.[0];
    if (url) break;
  }
  assert(url, "receiver did not start");
  const code = readFileSync(join(data, "setup.txt"), "utf8");
  browser = await chromium.launch({ channel: "chrome", headless: true });
  page = await browser.newPage({ viewport: { width: 1420, height: 900 } });
  page.setDefaultTimeout(15000);
  page.on("pageerror", (e) => errors.push(e.message));
  page.on("console", (e) => {
    if (["warning", "error"].includes(e.type()))
      errors.push(e.text().slice(0, 180));
  });
  const status = async () =>
    (
      await page.request.get(url + "/api/status", {
        headers: { "X-RuleRelay": "1" },
      })
    ).json();
  const click = async (name, parent = page) =>
    parent.getByRole("button", { name }).first().click();
  const shot = async (name) => {
    await delay(400);
    assert(
      await page.evaluate(
        () => document.documentElement.scrollWidth <= innerWidth,
      ),
      "horizontal overflow",
    );
    await page.screenshot({
      path: join(dist, "preview-lines" + name + ".png"),
      fullPage: true,
    });
  };
  await page.goto(url, { waitUntil: "domcontentloaded", timeout: 45000 });
  await page.locator("form input").first().fill(code);
  await page.locator("form input").last().fill(randomBytes(18).toString("hex"));
  await click("创建密码并进入");
  await page.locator('a[href="#lines"]').first().click();
  await page.getByText(/暂无线路/).waitFor();
  assert.equal((await status()).lines.auto, false);
  await click("测速设置");
  await page
    .getByRole("dialog")
    .locator("input")
    .fill("https://check.example.test/health");
  await page.getByRole("switch", { name: "自动故障切换" }).click();
  await click("保存设置");
  await page.getByText("等待启用线路").waitFor();
  await click("批量导入");
  const id = randomUUID();
  const share = (ps, net, tls = "") =>
    "vmess://" +
    Buffer.from(
      JSON.stringify({
        v: "2",
        ps,
        net,
        tls,
        id,
        add: "127.0.0.1",
        port: node.address().port,
        aid: 0,
        scy: "auto",
      }),
    ).toString("base64");
  const a = share("研发专网 · 主线", "tcp"),
    b = share("研发专网 · 备用", "ws", "tls"),
    c = share("测试环境", "tcp", "tls");
  await page
    .getByRole("dialog")
    .locator("textarea")
    .fill([a, b, c, b, "vmess://invalid"].join("\n"));
  await click("导入线路");
  await page.getByText("新增 3 条，跳过重复 1 条，失败 1 条").waitFor();
  await page.getByText(/第 5 行/).waitFor();
  const cfg = (await status()).lines;
  assert.equal(cfg.selected, "");
  assert(!JSON.stringify(cfg).includes(id));
  assert.equal(cfg.auto, true);
  const row = (s) => page.getByRole("row").filter({ hasText: s });
  await click(/启\s*用/, row("主线"));
  await page.getByText("恢复系统网络").waitFor();
  await page.locator(".lineList .ant-alert-close-icon").click();
  await click(/启\s*用/, row("备用"));
  await page.locator(".lineSelected h2").filter({ hasText: "备用" }).waitFor();
  await delay(3300);
  await shot("");
  await page.setViewportSize({ width: 390, height: 844 });
  await shot("-mobile");
  await page.setViewportSize({ width: 1420, height: 900 });
  await page.reload();
  await page.locator(".lineSelected h2").filter({ hasText: "备用" }).waitFor();
  await click(/测\s*速/, row("主线"));
  await row("主线").getByText("未通过").waitFor();
  await click("全部测速");
  await page.getByText("未通过 3").waitFor();
  assert.equal((await status()).lines.selected, cfg.nodes[1].id);
  await click("恢复系统网络");
  await click("确认恢复");
  await page
    .locator(".lineSelected h2")
    .filter({ hasText: "系统网络" })
    .waitFor();
  await click("移除 研发专网 · 备用", row("备用"));
  await click(/移\s*除/, page.locator(".ant-popconfirm:visible"));
  await row("备用").waitFor({ state: "hidden" });
  const after = (await status()).lines;
  assert.equal(after.nodes.length, 2);
  assert.equal(after.selected, "");
  assert.deepEqual(errors, []);
  console.log(
    "Windows receiver UI OK: setup, settings, import, invalid rows, duplicate, select, switch, single/batch probes, restore, delete, responsive layouts",
  );
} catch (e) {
  if (page)
    await page
      .screenshot({ path: join(dist, "build-tmp/line-failure.png") })
      .catch(() => {});
  console.error(errors);
  throw e;
} finally {
  if (browser) await browser.close();
  node.close();
  server.kill();
}
