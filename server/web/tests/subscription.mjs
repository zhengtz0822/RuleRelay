// Started only by TestSubscriptionBrowser with a private Go HTTPS fixture.
import { chromium } from "@playwright/test";
import assert from "node:assert/strict";
import { randomBytes } from "node:crypto";
import { fileURLToPath } from "node:url";
import { join } from "node:path";
import { setTimeout as delay } from "node:timers/promises";
const dist = fileURLToPath(new URL("../../../dist/", import.meta.url));
const server = process.argv[2];
assert.match(server, /^http:\/\/127\.0\.0\.1:\d+$/);
const browser = await chromium.launch({ channel: "chrome", headless: true });
const page = await browser.newPage({ viewport: { width: 1420, height: 940 } });
const errors = [];
page.setDefaultTimeout(12000);
page.on("pageerror", (e) => errors.push(e.message));
page.on("console", (e) => {
  if (["warning", "error"].includes(e.type()))
    errors.push(e.text().slice(0, 160));
});
const click = (name, parent = page) =>
  parent.getByRole("button", { name }).first().click();
const row = (s) => page.getByRole("row").filter({ hasText: s });
const dialog = page.getByRole("dialog");
const nav = (key) => page.locator('nav a[href="#' + key + '"]').click();
const post = async (path, data) => {
  const r = await page.request.post(server + "/api/" + path, {
    headers: { "X-RuleRelay": "1" },
    data,
  });
  assert(r.ok(), await r.text());
};
const choose = async (id, text, multi = false) => {
  await page.locator("#" + id).click();
  await page
    .locator(
      ".ant-select-dropdown:has(#" +
        id +
        "_list) .ant-select-item-option:visible",
    )
    .filter({ hasText: text })
    .first()
    .click();
  if (multi) await page.keyboard.press("Escape");
  await page
    .locator("#" + id + "[aria-expanded=true]")
    .waitFor({ state: "hidden" });
};
async function shot(name) {
  await delay(350);
  assert(
    await page.evaluate(
      () => document.documentElement.scrollWidth <= innerWidth,
    ),
  );
  await page.screenshot({
    path: join(dist, "preview-subscription" + name + ".png"),
    fullPage: true,
  });
}
try {
  await page.goto(server + "/#subscriptions", { timeout: 30000 });
  await page.locator("form input").first().fill(process.env.RR_TEST_SETUP);
  await page.locator("form input").last().fill(randomBytes(12).toString("hex"));
  await click("创建密码并进入");
  await click("添加订阅");
  await dialog.getByPlaceholder("例如 研发专网").fill("生产专网");
  await shot("-add");
  await dialog.locator('input[type="password"]').fill(process.env.RR_TEST_FEED);
  await click("保存并更新");
  await page.getByText("3 条订阅线路", { exact: true }).waitFor();
  await nav("lines");
  await click(/启\s*用/, row("主线"));
  await page.locator(".lineSelected h2").filter({ hasText: "主线" }).waitFor();
  await nav("subscriptions");
  await page.reload();
  await page.getByText("每 6 小时", { exact: true }).waitFor();
  await click("添加订阅");
  await dialog.getByPlaceholder("例如 研发专网").fill("实验环境");
  await dialog
    .locator('input[type="password"]')
    .fill(process.env.RR_TEST_FEED.replace("/feed?", "/lab?"));
  await click("保存并更新");
  await page.getByText("2 条订阅线路", { exact: true }).waitFor();
  await delay(3300);
  await shot("");
  await page.setViewportSize({ width: 390, height: 844 });
  await shot("-mobile");
  await page.setViewportSize({ width: 1420, height: 940 });
  await nav("lines");
  await choose("line-source", "实验环境");
  await row("主线").waitFor({ state: "hidden" });
  await row("实验室入口").waitFor();
  assert.equal(await page.locator(".lineDesktop tr[data-row-key]").count(), 2);
  await choose("line-source", "生产专网");
  await row("主线").waitFor();
  assert.equal(await page.locator(".lineDesktop tr[data-row-key]").count(), 3);
  await choose("line-source", "全部来源");
  await row("实验室入口").waitFor();
  assert.equal(await page.locator(".lineDesktop tr[data-row-key]").count(), 5);
  for (const name of ["研发一号", "研发二号", "测试账号"])
    await post("peer", { op: "save", name, enabled: true });
  await nav("groups");
  await page.getByText(/3 人未分组/).waitFor();
  await click("新建分组");
  await dialog.getByPlaceholder("例如 研发组").fill("研发组");
  await choose("route-primary", "生产专网 / 研发专网 · 备用");
  await choose("route-backups", "生产专网 / 测试环境", true);
  await choose("route-members", "研发一号", true);
  await choose("route-members", "研发二号", true);
  await click("保存分组");
  await page.getByText(/2 人继承/).waitFor();
  await click("新建分组");
  await dialog.getByPlaceholder("例如 研发组").fill("测试组");
  await choose("route-primary", "实验环境 / 实验室入口");
  await choose("route-members", "测试账号", true);
  await click("保存分组");
  await page.getByText("测试组", { exact: true }).waitFor();
  await nav("peers");
  await click("分配出口", row("研发二号"));
  await choose("route-primary", "实验环境 / 实验室备用");
  await click("保存分配");
  await row("研发二号").getByText("个人", { exact: true }).waitFor();
  await delay(3250);
  await shot("-people");
  await nav("groups");
  await page.getByText(/1 人单独指定/).waitFor();
  await shot("-groups");
  await page.setViewportSize({ width: 390, height: 844 });
  await shot("-groups-mobile");
  await page.setViewportSize({ width: 1420, height: 940 });
  await nav("subscriptions");
  await click("订阅设置");
  assert.equal(await dialog.locator('input[type="password"]').inputValue(), "");
  assert(await dialog.getByRole("button", { name: "移除订阅" }).isDisabled());
  await dialog.locator(".ant-select").click();
  await page
    .locator(".ant-select-item-option")
    .filter({ hasText: "仅手动" })
    .click();
  await click("保存设置", dialog);
  await page
    .locator(".subscription")
    .getByText("仅手动", { exact: true })
    .waitFor();
  await click("立即更新");
  await page.getByText(/HTTP 503/).waitFor();
  await page.getByText("3 条订阅线路", { exact: true }).waitFor();
  await click("立即更新");
  await page
    .locator(".subscription")
    .filter({ hasText: "生产专网" })
    .getByText("2 条订阅线路", { exact: true })
    .waitFor();
  await nav("lines");
  await row("主线").getByText("已下架").waitFor();
  await click(/启\s*用/, row("研发专网 · 备用"));
  await row("主线").waitFor({ state: "hidden" });
  await click("恢复系统网络");
  await click("确认恢复");
  await page
    .locator(".lineSelected h2")
    .filter({ hasText: "系统网络" })
    .waitFor();
  await nav("groups");
  await click(
    "编辑分组",
    page.locator(".groupCard").filter({ hasText: "研发组" }),
  );
  await choose("route-primary", "实验环境 / 实验室入口");
  await click("保存分组");
  await dialog.waitFor({ state: "hidden" });
  await nav("subscriptions");
  await click("订阅设置");
  await click("移除订阅", dialog);
  await click("确认移除");
  await page
    .locator(".subscription")
    .filter({ hasText: "生产专网" })
    .waitFor({ state: "hidden" });
  await nav("lines");
  await row("实验室入口").waitFor();
  await nav("subscriptions");
  await page.getByRole("button", { name: "添加订阅" }).waitFor();
  assert.deepEqual(errors, []);
} catch (e) {
  await page
    .screenshot({ path: join(dist, "build-tmp/failed-subscription.png") })
    .catch(() => {});
  console.error(errors);
  throw e;
} finally {
  await browser.close();
}
