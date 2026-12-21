// Run through TestUsagePanelsBrowser. Only its disposable workspaces are edited.
const playwright = process.env.KAMACU_PLAYWRIGHT_PACKAGE || "playwright";
const { chromium } = require(playwright);
const { expect } = require(playwright + "/test");
const assert = require("node:assert/strict");

(async () => {
  const base = process.argv[2];
  const browser = await chromium.launch({
    executablePath: process.env.KAMACU_BROWSER_EXECUTABLE,
    args: ["--no-sandbox"],
  });
  const errors = [];
  const polls = [];
  const axeScript = process.env.KAMACU_AXE_SCRIPT;
  async function openPage(options) {
    const page = await browser.newPage(options);
    page.setDefaultTimeout(7500);
    if (axeScript) await page.addInitScript({path: axeScript});
    page.on("pageerror", e => errors.push(e.message));
    await page.route("**/api/**", route => {
      const url = new URL(route.request().url());
      const path = url.pathname;
      if (path === "/api/usage") {
        polls.push(url.searchParams.get("provider"));
        return route.continue();
      }
      if (/^\/api\/(workspaces|projects|tasks)(\/|$)/.test(path)) return route.continue();
      const fixtures = {
        "/api/agents": [
          { id: 1, engine: "claude", name: "Claude Code", is_default: true },
          { id: 3, engine: "codex", name: "Codex" },
        ],
        "/api/monitor": { profiles: [{id: 1, name: "Local", backend: "codex_cli"}], default_profile_id: 1, workspaces: [{ id: 1, name: "Personal", profile_id: null }] },
        "/api/settings": {},
        "/api/inbox": { items: [], pending_count: 0, has_more: false },
      };
      return route.fulfill({ json: fixtures[path] ?? [] });
    });
    return page;
  }
  async function checkAccessibility(locator) {
    if (!axeScript) return;
    const violations = await locator.evaluate(async (element) => {
      const result = await window.axe.run(element, {
        runOnly: {type: "tag", values: ["wcag2a", "wcag2aa", "wcag21a", "wcag21aa", "wcag22aa"]},
        resultTypes: ["violations"],
      });
      return result.violations.map(({id, nodes}) => [id, nodes.map(node => node.target)]);
    });
    assert.deepEqual(violations, []);
  }
  const shot = async (page, name) => {
    if (process.env.KAMACU_USAGE_SHOTS) {
      await page.screenshot({path: process.env.KAMACU_USAGE_SHOTS + "/" + name + ".png", animations: "disabled"});
    }
  };
  try {
    const page = await openPage({ viewport: {width: 1280, height: 900} });
    const button = name => page.getByRole("button", {name, exact: true});
    const indicators = page.getByRole("button", { name: /quota details$/ });
    const settings = async () => {
      await button("Workspace: Personal").click();
      await page.getByRole("menuitem", {name: /Manage workspaces/}).click();
      await button("Settings for Personal").click();
      await expect(page.getByRole("group", {name: "Usage panels"})).toBeVisible();
    };
    const close = async () => {
      await page.keyboard.press("Escape");
      await expect(button("Settings for Personal")).toBeVisible();
      await page.keyboard.press("Escape");
      await expect(page.getByRole("dialog")).toHaveCount(0);
    };
    const toggle = async (name, checked) => {
      const box = page.getByRole("checkbox", { name, exact: true });
      const saved = page.waitForResponse(r => r.url().endsWith("/api/workspaces/1") && r.request().method() === "PATCH");
      await box.click();
      assert.equal((await saved).status(), 200);
      await expect(box).toBeChecked({ checked });
      await expect(box).toBeEnabled();
    };
    await page.goto(base + "/projects/1");
    await expect(button("Claude Not configured quota details")).toContainText("Not configured");
    assert.deepEqual([...new Set(polls)], ["claude"]);
    await settings();
    await checkAccessibility(page.getByRole("group", {name: "Usage panels"}));
    await shot(page, "settings");
    await toggle("Claude", false);
    await toggle("OpenAI / Codex", true);
    await toggle("Google Gemini", true);
    await close();
    await expect(indicators).toHaveCount(2);
    await expect(page.getByRole("button", {name: /^Claude .*quota details$/})).toHaveCount(0);
    for (const [label, used] of [["OpenAI 5h", 22], ["Gemini", 90]]) {
      const percent = await button(label + " quota details").locator("[style*='width']").evaluate(fill => {
        const track = fill.parentElement.getBoundingClientRect();
        return Math.round(100 * fill.getBoundingClientRect().width / track.width);
      });
      assert.equal(percent, used);
    }
    await button("OpenAI 5h quota details").hover();
    await expect(page.getByText("17.25")).toBeVisible();
    await expect(page.getByText(/78% left/)).toBeVisible();
    await checkAccessibility(page.locator('[data-slot="hover-card-content"]'));
    await shot(page, "openai");
    const refreshed = page.waitForRequest(r => r.url().endsWith("/api/usage?provider=openai&refresh=1"));
    await button("Refresh OpenAI / Codex quota").click();
    await refreshed;
    await button("Gemini quota details").hover();
    await expect(page.getByText("gemini-2.5-pro")).toBeVisible();
    await expect(page.getByText("65 remaining")).toBeVisible();
    await expect(page.getByText("17.25")).toBeHidden();
    await checkAccessibility(page.locator('[data-slot="hover-card-content"]'));
    await shot(page, "gemini");
    polls.length = 0;
    await page.goto(base + "/projects/1/tasks/1");
    await expect(indicators).toHaveCount(2);
    assert.deepEqual([...new Set(polls)].sort(), ["gemini", "openai"]);
    await settings();
    await toggle("Claude", true);
    await close();
    await expect(indicators).toHaveCount(3);
    await checkAccessibility(indicators.first().locator(".."));

    const mobile = await openPage({ hasTouch: true, isMobile: true, viewport: {width: 360, height: 740} });
    await mobile.goto(base + "/projects/1/tasks/1");
    await expect(mobile.getByRole("button", {name: /quota details$/})).toHaveCount(3);
    await shot(mobile, "mobile-task");
    await mobile.getByRole("button", {name: "Gemini quota details"}).tap();
    await expect(mobile.getByRole("dialog", {name: "Google Gemini quota"})).toContainText("65 remaining");
    await checkAccessibility(mobile.getByRole("dialog", {name: "Google Gemini quota"}));
    await shot(mobile, "mobile-popup");
    await mobile.goto(base + "/projects/1");
    await expect(mobile.getByRole("button", {name: /quota details$/})).toHaveCount(3);
    await shot(mobile, "mobile-board");
    assert.ok(await mobile.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth));
    await mobile.close();

    // The second workspace opted out. Moving its project to Personal should
    // pick up all three panels without changing the project's agent.
    polls.length = 0;
    await page.goto(base + "/projects/2");
    await expect(page.getByRole("heading", {name: "Sketch"})).toBeVisible();
    await expect(indicators).toHaveCount(0);
    assert.deepEqual(polls, []);
    const moved = await page.request.patch(base + "/api/projects/2", {
      data: {workspace_id: 1}, headers: {Origin: base},
    });
    assert.ok(moved.ok());
    await page.reload();
    await expect(indicators).toHaveCount(3);
    await page.goto(base + "/projects/1/tasks/1");
    await expect(indicators).toHaveCount(3);
    await settings();
    await toggle("Google Gemini", false);
    await toggle("OpenAI / Codex", false);
    await toggle("Claude", false);
    await close();
    await expect(indicators).toHaveCount(0);
    polls.length = 0;
    await page.clock.install();
    await page.reload();
    await expect(button("Review project scope")).toBeVisible();
    await expect(indicators).toHaveCount(0);
    assert.deepEqual(polls, []);

    // API and MCP edits reach a tab that stays open. Only the newly
    // selected provider should start polling after the workspace refresh.
    const updated = await page.request.patch(base + "/api/workspaces/1", {
      data: {usage_panels: ["gemini"]}, headers: {Origin: base},
    });
    assert.ok(updated.ok());
    await page.clock.fastForward(61_000);
    await expect(button("Gemini quota details")).toBeVisible();
    await expect(indicators).toHaveCount(1);
    assert.deepEqual([...new Set(polls)], ["gemini"]);
    assert.deepEqual(errors, []);
  } finally {
    await browser.close();
  }
})().catch(err => { console.error(err); process.exitCode = 1; });
