// TestTVBrowser runs the built web app against a disposable Kamacu instance.
const { chromium } = require(process.env.KAMACU_PLAYWRIGHT_PACKAGE || "playwright");
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const [base, scratchpad, picture, received] = process.argv.slice(2);

(async () => {
  const browser = await chromium.launch({ executablePath: process.env.KAMACU_BROWSER_EXECUTABLE });
  const errors = [];
  const viewport = { width: 960, height: 540 };
  const page = await browser.newPage({ viewport, userAgent: "Android KamacuTV/1" });
  page.setDefaultTimeout(6000);
  page.on("pageerror", e => errors.push(e.message));
  const connections = [];
  page.on("websocket", ws => connections.push(new URL(ws.url()).pathname));
  page.on("request", req => {
    if (new URL(req.url()).pathname.startsWith("/api/audio")) errors.push(req.url());
  });
  const shot = async name => {
    if (process.env.KAMACU_TV_SHOTS) {
      await page.screenshot({ path: path.join(process.env.KAMACU_TV_SHOTS, name + ".png"), animations: "disabled" });
    }
  };
  const button = name => page.getByRole("button", { name, exact: true });
  const back = () => page.evaluate(() => window.KamacuTV.back());
  const press = async (...keys) => {
    for (const key of keys) await page.keyboard.press(key);
  };
  const focused = () => page.evaluate(() => document.activeElement.innerText?.trim() || document.activeElement.getAttribute("aria-label"));
  const headers = { "X-Kamacu-Token": "test" };
  const list = async () => (await page.request.get(base + "/api/frontends", { headers })).json();
  const waitForTV = async (name, mode) => {
    for (let i = 0; i < 80; i++) {
      const match = (await list()).find(tab => tab.name === name && tab.mode === mode);
      if (match) return match;
      await new Promise(resolve => setTimeout(resolve, 75));
    }
    throw Error("TV did not register as " + name);
  };
  let id;
  const inspect = async () => (await page.request.get(base + "/api/frontends/" + id, { headers })).json();
  const control = async (data, expected = 200) => {
    const response = await page.request.post(base + "/api/frontends/" + id + "/control", { data, headers });
    assert.equal(response.status(), expected, JSON.stringify(data) + " " + await response.text());
    if (expected !== 200) return;
    const result = await response.json();
    assert.equal(result.audio, "off");
    assert.equal(result.client_id, id);
    if ("fullscreen" in data) assert.equal(result.fullscreen, data.fullscreen);
    return result;
  };
  const open = (view, options = {}, expected) => control({ action: "open", view, ...options }, expected);
  const scroll = (value, expected) => control({ action: "scroll", value }, expected);
  const position = target => target.evaluate(el => el.scrollTop);
  const waitScroll = async (target, edge) => {
    await target.evaluate(async (el, edge) => {
      for (let i = 0; i < 80; i++) {
        const max = el.scrollHeight - el.clientHeight;
        if (max > 0 && (edge === "top" ? el.scrollTop === 0 :
          edge === "bottom" ? el.scrollTop >= max - 1 : el.scrollTop > 0 && el.scrollTop < max)) return;
        await new Promise(requestAnimationFrame);
      }
      throw Error("Expected " + edge + ", found " + el.scrollTop + "/" + (el.scrollHeight - el.clientHeight));
    }, edge);
  };
  try {
    // Populate the sessions drawer without starting dozens of processes.
    await page.route("**/api/agents/status", async route => {
      const response = await route.fetch();
      const sessions = await response.json();
      for (let taskId = 2; taskId <= 13; taskId++) {
        sessions.push({ live: true, taskId, projectId: 1, sessionId: "history-" + taskId, status: "idle",
          source: "manual", taskTitle: "Board row " + (taskId - 1), projectName: "Kamacu TV" });
      }
      await route.fulfill({ json: sessions });
    });
    await page.goto(base);
    await page.getByText("Navigate with the remote", { exact: true }).waitFor();
    const tv = await waitForTV("Kamacu TV", "navigate");
    id = tv.client_id;
    assert.equal(tv.audio, "off");
    assert.equal((await inspect()).controls, undefined);
    await control({ action: "click", ref: "test" }, 403);
    assert.equal(await page.locator('[data-slot="audio-controls"], [aria-label="Kamacu assistant"]').count(), 0);
    assert.equal(await focused(), "Views");
    await shot("board");
    const sidebar = page.locator('[data-slot="sidebar"][data-side="left"]');
    assert.equal(tv.sidebar_open, false);
    for (const open of [true, true, false, false]) {
      const state = await control({ action: "sidebar", sidebar_open: open });
      assert.equal(state.sidebar_open, open);
      assert.equal(state.mode, "navigate");
      assert.equal(state.route, "/projects/1");
      assert.equal(await sidebar.getAttribute("data-state"), open ? "expanded" : "collapsed");
      assert.equal(await page.evaluate(() => localStorage.getItem("kamacu.sidebar")), String(open));
      assert.equal((await inspect()).sidebar_open, open);
      assert.equal((await list()).find(tab => tab.client_id === id).sidebar_open, open);
      assert.equal(await focused(), "Views");
    }
    await control({ action: "click", ref: "test" }, 403);
    await control({ action: "scroll", value: "down", ref: "test" }, 403);
    await scroll("left", 400);
    await scroll("sideways", 400);
    const column = page.locator('[data-slot="board-column"] .overflow-y-auto').first();
    await scroll("down");
    await waitScroll(column, "middle");
    await press("PageUp");
    await waitScroll(column, "top");
    await press("PageDown");
    await waitScroll(column, "middle");
    await scroll("top");
    await waitScroll(column, "top");
    assert.equal(await focused(), "Views");
    // Android's keyboard otherwise intercepts arrows on the way to the cards.
    const search = page.getByRole("searchbox");
    const originalMode = await search.getAttribute("inputmode");
    await press("ArrowDown");
    assert.equal(await search.getAttribute("inputmode"), "none");
    await press("Enter");
    assert.equal(await search.getAttribute("inputmode"), originalMode);
    assert(await search.evaluate(el => document.activeElement === el));
    await button("Views").focus();
    await press("ArrowDown");
    await search.click();
    assert.equal(await search.getAttribute("inputmode"), originalMode);
    assert(await search.evaluate(el => document.activeElement === el));
    await button("Views").focus();
    await press("ArrowDown", "ArrowDown");
    assert.equal(await search.getAttribute("inputmode"), originalMode);
    assert.equal(await focused(), "Navigate with the remote");
    await press("ArrowDown", "ArrowDown", "ArrowDown");
    await waitScroll(column, "middle");
    await press("ArrowUp", "ArrowUp", "ArrowUp");
    assert.equal(await focused(), "Navigate with the remote");
    // Holding Down pages the board once the D-pad reaches the cards.
    await page.keyboard.down("ArrowDown");
    await page.keyboard.down("ArrowDown");
    await page.keyboard.up("ArrowDown");
    await waitScroll(column, "middle");
    await scroll("top");
    await press("ArrowUp");
    assert.equal(await focused(), "Navigate with the remote");
    await press("Enter");
    await page.waitForURL(base + "/projects/1/tasks/1");
    assert(await back());
    await page.waitForURL(base + "/projects/1");
    await button("Views").focus();
    await press("Enter");
    await page.getByRole("dialog").waitFor();
    assert.equal(await focused(), "Board");
    await shot("views");
    await open("inbox", {}, 409);
    await scroll("down", 409);
    await control({ action: "sidebar", sidebar_open: true }, 409);
    assert.equal((await inspect()).sidebar_open, false);
    assert(await back());
    await page.getByRole("dialog").waitFor({ state: "detached" });

    const screen = { x: 0, y: 0, ...viewport };
    const exit = page.getByRole("button", { name: /^Exit full screen/ });
    const checkScreen = async (name, selector) => {
      await exit.waitFor();
      assert.deepEqual(await page.locator(selector).boundingBox(), screen);
      assert.equal(await page.locator(".xterm-helper-textarea:focus,[data-slot=audio-controls]").count(), 0);
      await shot(name);
    };
    const artifacts = await (await page.request.get(base + "/api/tasks/1/artifacts")).json();
    const showArtifact = async (artifact_id, title) => {
      const result = await open("artifact", { artifact_id, fullscreen: true });
      assert.equal(result.artifact_id, artifact_id);
      const frame = page.locator('[data-tv-artifact] iframe');
      assert.equal(await frame.getAttribute("title"), title);
      assert.equal(await frame.getAttribute("sandbox"), "allow-scripts");
      assert.deepEqual(await frame.boundingBox(), screen);
      assert(await frame.evaluate(f => document.elementFromPoint(innerWidth - 24, 24) === f));
      await checkScreen(title, "[data-tv-artifact]:focus");
      return frame.contentFrame();
    };
    const reportID = artifacts.find(a => a.title === "Nightly report").id;
    const report = await showArtifact(reportID, "Nightly report");
    const doc = report.locator("html");
    await press("ArrowDown");
    await waitScroll(doc, "middle");
    assert.equal(await page.locator("[data-tv-artifact]:focus").count(), 1);
    await press("ArrowUp");
    await waitScroll(doc, "top");
    await press("Enter");
    assert.equal(await focused(), "Exit full screen");
    await press("ArrowDown");
    await waitScroll(doc, "middle");
    await scroll("bottom");
    await waitScroll(doc, "bottom");
    await scroll("up");
    await waitScroll(doc, "middle");
    await scroll("top");
    await waitScroll(doc, "top");
    await report.locator("h1").click();
    await press("ArrowDown");
    await waitScroll(doc, "middle");
    await press("PageUp");
    await waitScroll(doc, "top");
    assert(await back());
    await page.locator("[data-tv-artifact]:focus").waitFor();
    assert(await back());
    await button("Full screen artifact").waitFor();
    assert.equal((await scroll("down")).fullscreen, false);
    await waitScroll(page.frameLocator('iframe[title="Nightly report"]').locator("html"), "middle");
    const nested = await showArtifact(artifacts.find(a => a.title === "Nested report").id, "Nested report");
    await scroll("bottom");
    await waitScroll(nested.locator("main"), "bottom");
    await press("ArrowUp");
    await waitScroll(nested.locator("main"), "middle");
    const preview = await showArtifact(picture, "TV preview");
    assert.deepEqual(await preview.getByRole("img", { name: "Sunset" }).boundingBox(), screen);
    await scroll("down", 409);
    assert.equal((await control({ action: "close" })).fullscreen, false);

    const sessions = await (await page.request.get(base + "/api/sessions?task_id=1")).json();
    const task = sessions.find(session => session.kind === "agent").id;
    for (const session_id of [task, scratchpad]) {
      const response = await open("session", { session_id, fullscreen: true });
      assert.equal(response.session_id, session_id);
      await checkScreen(session_id === task ? "task-terminal" : "scratchpad", '[data-kamacu-session="' + session_id + '"]');
      const viewport = page.locator('[data-kamacu-session="' + session_id + '"] [data-tv-terminal]');
      await viewport.focus();
      const slider = viewport.locator(".xterm-scrollable-element .vertical .slider");
      const historyPosition = () => slider.evaluate(el => parseInt(el.style.top, 10));
      await page.waitForFunction(() => Array.from(document.querySelectorAll(".vertical .slider")).some(el =>
        el.getClientRects().length && parseInt(el.style.top, 10) > 0));
      const bottom = await historyPosition();
      await scroll("top");
      await page.waitForFunction(el => parseInt(el.style.top, 10) === 0, await slider.elementHandle());
      await press("ArrowDown");
      await page.waitForFunction(el => parseInt(el.style.top, 10) > 0, await slider.elementHandle());
      assert(await historyPosition() < bottom);
      await scroll("bottom");
      assert.equal((await inspect()).session_id, session_id);
      assert.equal(await page.locator(".xterm-helper-textarea:focus").count(), 0);
      await press("Enter");
      await page.locator(".xterm-helper-textarea:focus").waitFor({state:"attached"});
      assert(await back());
      await page.locator("[data-tv-terminal]:focus").waitFor();
      assert(await back());
      await button("Full screen terminal").waitFor();
    }
    assert.equal(fs.readFileSync(received, "utf8"), "");
    await open("task", { task_id: 1, tab: "diff", fullscreen: true });
    await page.waitForFunction(() => document.body.innerText.includes("Full screen TV diff"));
    assert.deepEqual(await exit.evaluate(el => {
      let parent = el;
      while (parent && getComputedStyle(parent).position !== "fixed") parent = parent.parentElement;
      const {x, y, width, height} = parent.getBoundingClientRect();
      return {x, y, width, height};
    }), screen);
    await shot("diff");
    await scroll("bottom");
    await waitScroll(page.locator(".diff-scroll"), "bottom");
    assert(await back());
    await exit.waitFor({state:"hidden"});
    await open("inbox");
    await page.getByRole("heading", { name: "Inbox" }).waitFor();
    const inboxPage = page.locator("main .overflow-y-auto").first();
    await waitScroll(inboxPage, "top");
    await scroll("down");
    const firstPage = await position(inboxPage);
    assert(firstPage > 0);
    await press("PageDown");
    assert(await position(inboxPage) > firstPage);
    await scroll("top");
    await waitScroll(inboxPage, "top");
    await button("Expand active sessions").click();
    const sessionsList = page.locator("[data-sessions-list]");
    await waitScroll(sessionsList, "top");
    await scroll("bottom");
    await waitScroll(sessionsList, "bottom");
    const listBottom = await position(sessionsList);
    await press("PageUp");
    assert(await position(sessionsList) < listBottom);
    assert.equal(await position(inboxPage), 0);
    await button("Collapse active sessions").click();
    await page.route("**/api/sessions", async route => {
      const response = await route.fetch();
      const sessions = await response.json();
      for (let i = 1; i <= 16; i++) {
        sessions.push({ id: "shell-" + i, label: "Shell " + i, status: "exited", createdAt: new Date().toISOString() });
      }
      await route.fulfill({ json: sessions });
    });
    await open("terminal");
    const rail = page.locator("[data-session-rail]");
    await waitScroll(rail, "top");
    await scroll("bottom");
    await waitScroll(rail, "bottom");
    await press("PageUp");
    await waitScroll(rail, "middle");

    for (const [view, options] of [["workspace",{workspace_id:1}],["inbox"],["automations"],["activity"],
      ["notifications"],["import"],["terminal"],["board",{project_id:1}]]) {
      await open(view, options);
    }
    // Local settings use the shared browser permission. A remote cannot
    // change its own control level or reconnect a disabled display.
    await button("Views").focus();
    await press("ArrowRight", "ArrowRight", "ArrowRight", "Enter");
    await page.getByLabel("Browser name").fill("Living room TV");
    await page.getByLabel("MCP control").selectOption("interact");
    await button("Save browser").click();
    assert.equal((await waitForTV("Living room TV", "interact")).client_id, id);
    await shot("settings");
    assert.equal((await control({ action: "sidebar", sidebar_open: true })).sidebar_open, true);
    await button("Toggle sidebar").click();
    await page.waitForSelector('[data-slot="sidebar"][data-state="collapsed"]');
    const settings = await inspect();
    assert.equal(settings.sidebar_open, false);
    assert(!settings.controls.some(c => ["Browser name","MCP control","Save browser"].includes(c.label)));
    const inbox = settings.controls.find(c => c.label === "Inbox");
    assert(inbox);
    await control({ action: "click", ref: inbox.ref });
    await page.waitForURL(base + "/inbox");
    await page.reload();
    const previous = id;
    id = (await waitForTV("Living room TV", "interact")).client_id;
    assert.notEqual(id, previous);
    await open("settings", {section:"assistant"});
    await page.getByLabel("MCP control").selectOption("off");
    await button("Save browser").click();
    await page.getByText("Control off", {exact:true}).waitFor();
    await page.reload();
    await page.getByText("Control off", {exact:true}).waitFor();
    assert.deepEqual(await list(), []);
    await control({ action: "open", view:"inbox" }, 404);
    assert(connections.includes("/api/frontends/ws"));
    assert(!connections.includes("/api/audio/ws"));
    assert.deepEqual(errors, []);
    console.log("TV navigation, sidebar, content scrolling, sandboxed previews, sessions, diff and local permissions passed.");
  } catch (e) {
    await shot("failure");
    console.error(await focused(), (await page.locator("body").innerText()).slice(0, 900), errors);
    throw e;
  } finally {
    await browser.close();
  }
})().catch(e => { console.error(e); process.exitCode = 1; });
