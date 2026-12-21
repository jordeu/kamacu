// KAMACU_BROWSER_TEST=1 go test ./internal/api -run '^TestSessionImportBrowser$'
const { chromium } = require(process.env.KAMACU_PLAYWRIGHT_PACKAGE || "playwright");
const assert = require("node:assert/strict");
const path = require("node:path");

(async () => {
  const base = process.argv[2];
  const browser = await chromium.launch({ executablePath: process.env.KAMACU_BROWSER_EXECUTABLE, args: ["--no-sandbox"] });
  const errors = [];
  const page = await browser.newPage({ viewport: { width: 1366, height: 900 } });
  page.setDefaultTimeout(7500);
  page.on("pageerror", (e) => errors.push(e.message));
  const capture = async (name) => {
    if (process.env.KAMACU_BROWSER_SCREENSHOTS) await page.screenshot({path: path.join(process.env.KAMACU_BROWSER_SCREENSHOTS, name + ".png")});
  };
  const button = (name) => page.getByRole("button", { name, exact: true });
  const get = async (url) => (await page.request.get(base + "/api/" + url)).json();
  try {
    await page.route("**/api/**", (route) => {
      const url = new URL(route.request().url());
      if (/^\/api\/(agents|tasks|projects|setup|session-import|workspaces|worktrees|settings)(\/\d+)?(\/status|\/tasks|\/context)?$/.test(url.pathname)) {
        return route.continue();
      }
      if (url.pathname === "/api/monitor") return route.fulfill({ json: { profiles: [], default_profile_id: null, workspaces: [] } });
      if (url.pathname === "/api/notifications/rules") return route.fulfill({ json: [{ id: "rules", revision: 1, status: "active", rules: [] }] });
      if (url.pathname === "/api/inbox-agent/config") return route.fulfill({ json: { profile_id: null, revision: 1, rules: [], context_bytes: 1500000, output_tokens: 4000, timeout_seconds: 300 } });
      return route.fulfill({ json: [] });
    });
    await page.goto(base);
    await page.getByRole("heading", { name: "Welcome to Kamacu" }).waitFor();
    await page.getByText(/Diff will use VS Code/).waitFor();
    await page.getByText("2 sessions in 1 project", { exact: false }).waitFor();
    assert.equal(await page.getByRole("radio").count(), 5);
    await page.getByRole("radio", {name: "Google Antigravity"}).check();
    await page.getByRole("radio", {name: "Claude Code"}).check();
    await capture("setup");
    await page.setViewportSize({width: 390, height: 844});
    await capture("mobile-setup");
    await page.getByLabel("History", {exact: true}).selectOption("14");
    await page.getByText("3 sessions in 1 project", {exact: false}).waitFor();
    await button("Review sessions").click();
    await page.getByText("Install to resume").waitFor();
    await page.getByRole("combobox",{name:"Workspace for new projects"}).selectOption("new");
    await page.getByLabel("Workspace name").fill("Studio");
    await capture("mobile-review");
    assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth));
    await page.setViewportSize({width:1366,height:900});
    await page.getByLabel("History", {exact:true}).selectOption("7");
    const project = page.getByRole("checkbox", { name: "Select project Atlas" });
    await page.getByText("1 session recorded on a different branch").waitFor();
    await page.getByText("Recorded on previous. Resume uses the current checkout.").waitFor();
    await project.check();
    await button("Import 2 sessions").waitFor();
    const search = page.getByRole("searchbox", {name: "Search sessions"});
    await search.fill("navigation");
    await page.getByText("1 session selected outside this search").waitFor();
    await search.clear();
    await page.getByRole("checkbox", { name: "Improve keyboard navigation" }).uncheck();
    await capture("review");
    assert.equal((await get("projects")).length,0);
    await button("Import 1 session").click();
    await page.waitForURL(/\/projects\/\d+$/);
    await page.getByRole("article").getByText("Fix search").click();
    await page.getByText("Original folder").waitFor();
    await button("Resume session").waitFor();
    await button("Task actions").click();
    assert.equal(await page.getByText("Clean up worktree").count(),0);
    await page.keyboard.press("Escape");
    assert.equal((await get("tasks")).length,1);
    assert.equal((await get("workspaces")).find((w) => w.name === "Studio").id,(await get("projects"))[0].workspace_id);
    await page.reload();
    await button("Resume session").waitFor();
    const sidebar = page.getByRole("navigation", { name: "Workspace navigation" });
    assert.equal(await sidebar.locator('a[href="/import"]').count(), 0);
    await sidebar.getByRole("link", { name: "Settings", exact: true }).click();
    await page.getByRole("tab", { name: "Agents" }).click();
    await button("Configure Google Antigravity").click();
    await page.getByText("agy login", {exact: true}).waitFor();
    await page.keyboard.press("Escape");
    const importLink = page.getByRole("region", { name: "Coding agents" })
      .getByRole("link", { name: "Import recent sessions" });
    assert.equal(await importLink.getAttribute("href"), "/import");
    await page.getByRole("tab", { name: "Workspace" }).click();
    const ide = page.locator("#open-in-ide");
    await ide.getByText("Automatic (VS Code)", { exact: true }).waitFor();
    await ide.getByRole("button", { name: "Detect" }).click();
    await ide.getByText(/Scan complete/).waitFor();
    assert.equal((await get("settings")).ide_editor.value, "auto");
    const finder = page.getByRole("searchbox", { name: "Find a setting" });
    await finder.fill("import sessions");
    await finder.press("Enter");
    await importLink.and(page.locator(":focus")).waitFor();
    await page.keyboard.press("Enter");
    await page.getByText(/1 already in Kamacu/).waitFor();
    assert.equal(await page.getByRole("checkbox",{name:"Fix search"}).count(),0);
    await page.getByRole("searchbox",{name:"Search sessions"}).fill("navigation");
    await button("Select matches").click();
    await button("Import 1 session").waitFor();
    await button("Cancel").click();
    await page.waitForURL(/\/projects\/\d+$/);
    assert.equal((await get("tasks")).length,1);
    assert.deepEqual(errors,[]);
  } catch (error) {
    await capture("failed");
    console.error(await page.locator("body").innerText(),errors);
    throw error;
  } finally {
    await browser.close();
  }
})();
