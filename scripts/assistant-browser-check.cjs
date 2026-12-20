// Invoked by cmd/kamacu.TestAssistantBrowser against a private instance.
const assert = require("node:assert/strict");
const { spawn } = require("node:child_process");
const fs = require("node:fs");
const path = require("node:path");
const readline = require("node:readline");
const { chromium } = require(process.env.KAMACU_PLAYWRIGHT_PACKAGE || "playwright");
const [base, dir, binary, shellID, agentID, messageID] = process.argv.slice(2);

async function mcpClient() {
  const agent = spawn(binary, ["mcp", "serve"], {
    cwd: dir, stdio: ["pipe", "pipe", "inherit"],
    env: { ...process.env, HOME: dir, KAMACU_TASK_ID: "0", KAMACU_SESSION_ID: "" },
  });
  const reader = readline.createInterface({ input: agent.stdout })[Symbol.asyncIterator]();
  let id = 0;
  async function rpc(method, params) {
    agent.stdin.write(JSON.stringify({ jsonrpc: "2.0", id: ++id, method, params }) + "\n");
    const result = await reader.next();
    assert(!result.done, "MCP server stopped unexpectedly");
    const msg = JSON.parse(result.value);
    assert.equal(msg.id, id);
    if (msg.error) throw new Error(JSON.stringify(msg.error));
    if (msg.result.isError) throw new Error(msg.result.content[0].text);
    return msg.result;
  }
  await rpc("initialize", { protocolVersion: "2025-11-25", capabilities: {}, clientInfo: { name: "test", version: "1" } });
  agent.stdin.write(JSON.stringify({ jsonrpc: "2.0", method: "notifications/initialized" }) + "\n");
  return {
    close: () => agent.stdin.end(),
    call: async (name, args = {}) => (await rpc("tools/call", { name, arguments: args })).structuredContent,
  };
}

async function eventually(get, label) {
  const deadline = Date.now() + 8500;
  while (Date.now() < deadline) {
    const value = await get();
    if (value) return value;
    await new Promise(resolve => setTimeout(resolve, 100));
  }
  throw new Error("Timed out waiting for " + label);
}

async function run() {
  const browser = await chromium.launch({
    executablePath: process.env.KAMACU_BROWSER_EXECUTABLE,
    args: ["--use-fake-device-for-media-stream", "--use-fake-ui-for-media-stream", "--mute-audio", "--disable-background-networking"],
    env: { ...process.env, PIPEWIRE_REMOTE: "no-physical-devices", PULSE_SERVER: "unix:" + dir + "/no-pulse" },
  });
  const mcp = await mcpClient();
  const list = async () => (await mcp.call("list_frontends")).items;
  const sessions = async () => (await mcp.call("list_sessions", { scope: "assistant" })).items;
  const inspect = (client_id, offset = 0) => mcp.call("get_frontend", { client_id, offset });
  const control = (client_id, action, params = {}) => mcp.call("control_frontend", { client_id, action, ...params });
  const open = (id, view, params) => control(id, "open", { view, ...params });
  const errors = [];
  let page;
  const capture = async name => {
    if (process.env.KAMACU_ASSISTANT_SCREENSHOTS) await page.screenshot({
      path: path.join(process.env.KAMACU_ASSISTANT_SCREENSHOTS, name + ".png"), animations: "disabled",
    });
  };
  try {
    const ctx = await browser.newContext({ viewport: { width: 1340, height: 850 } });
    ctx.setDefaultTimeout(7500);
    ctx.on("page", p => p.on("pageerror", e => errors.push(e.message)));
    await ctx.route("**/*", route => {
      const {pathname, origin} = new URL(route.request().url());
      if (origin !== base) return route.abort();
      const fixtures = {
        "/api/pending": {id:"",state:"idle",items:[]},
        "/api/monitor": {profiles:[],default_profile_id:null,workspaces:[],usage:{}},
        "/api/notifications/status": {pending_count:0,processing:null},
        "/api/automations/activity": {items:[],has_more:false},
        "/api/worktrees": {counts:{total:0,orphaned:0},projects:[]},
        "/api/integrations": [{engine:"claude",mcp:"registered",enabled:true,managed:true,available:true}],
      };
      return fixtures[pathname] ? route.fulfill({ json: fixtures[pathname] }) : route.continue();
    });
    await ctx.addInitScript(() => {
      if (!navigator.mediaDevices) return;
      window.tracks = [];
      window.audioFrames = 0;
      window.frontends = [];
      window.WebSocket = class extends WebSocket {
        constructor(...args) {
          super(...args);
          if (this.url.endsWith("/api/frontends/ws")) window.frontends.push(this);
        }
        send(data) {
          if (this.url.endsWith("/api/audio/ws") && data instanceof ArrayBuffer) window.audioFrames++;
          super.send(data);
        }
      };
      const open = navigator.mediaDevices.getUserMedia.bind(navigator.mediaDevices);
      navigator.mediaDevices.getUserMedia = async options => {
        if (window.deny) throw new DOMException("Test", "NotAllowedError");
        if (window.delayGrant) await new Promise(resolve => { window.grant = resolve; });
        const stream = await open(options);
        window.tracks.push(...stream.getAudioTracks());
        return stream;
      };
      const connect = AudioWorkletNode.prototype.connect;
      AudioWorkletNode.prototype.connect = function (...args) {
        window.meter = this.context.createAnalyser();
        window.meter.smoothingTimeConstant = 0;
        connect.call(this, window.meter);
        return connect.apply(this, args);
      };
      window.hearsReply = () => {
        if (!window.meter) return false;
        const values = new Float32Array(window.meter.frequencyBinCount);
        window.meter.getFloatFrequencyData(values);
        const index = Math.round(1000 * window.meter.fftSize / window.meter.context.sampleRate);
        return Math.max(...values.slice(index - 2, index + 3)) > -42;
      };
    });
    page = await ctx.newPage();
    const button = (name, area = page) => area.getByRole("button", { name, exact: true });
    const launcher = button("Kamacu assistant");
    const menu = page.getByRole("dialog", { name:"Assistant controls" });
    const terminal = page.getByRole("region", { name:"Assistant terminal" });
    const showMenu = async () => {
      if (!await menu.isVisible()) await launcher.click();
      await menu.waitFor();
    };
    const closeMenu = async () => {
      if (await menu.isVisible()) await page.keyboard.press("Escape");
      await menu.waitFor({state:"hidden"});
    };
    await page.goto(base + "/settings?section=agents&agent=assistant");
    await launcher.waitFor();
    assert(!await terminal.isVisible());
    await page.getByLabel("Browser name").fill("Office laptop");
    await button("Save browser").click();
    const first = await eventually(async () => (await list()).find(tab => tab.name === "Office laptop"), "browser name");
    const id = first.client_id;
    assert.equal(first.section, "assistant");
    assert.equal(first.mode, "navigate");
    assert.equal((await inspect(id)).controls, undefined);
    await assert.rejects(control(id, "click", {ref:"no"}), /navigation only/);
    const select = page.getByLabel("Assistant agent");
    const prompt = page.getByLabel("Startup prompt");
    const claude = await select.inputValue();
    assert.equal(await prompt.inputValue(), "/voice call");
    const codex = await select.locator("option").filter({hasText:"Codex"}).first().getAttribute("value");
    await select.selectOption(codex);
    assert.equal(await prompt.inputValue(), "/voice");
    await prompt.fill("/my-call");
    await button("Save assistant").click();
    await page.getByText("Saved for the next start.").waitFor();
    await select.selectOption(claude);
    assert.equal(await prompt.inputValue(), "/voice call");
    await button("Save assistant").click();
    await page.getByText("Saved for the next start.").waitFor();
    assert.equal((await mcp.call("get_assistant")).prompts[codex], "/my-call");
    await capture("settings");
    const contextToggle = page.locator("summary").filter({hasText:"Skills and context"});
    await contextToggle.click();
    assert(await page.getByLabel("Follow global Always rules").isChecked());
    await button("Select none").click();
    await page.getByLabel("Assistant instructions").fill("Keep replies short.");
    await page.getByLabel("Select demo from Project").click();
    await page.getByLabel("Select project memory from Project").click();
    await button("Save context").click();
    await page.getByText("Context saved for the next start.").waitFor();
    const savedContext = await mcp.call("get_assistant_context");
    assert.equal(savedContext.instructions, "Keep replies short.");
    assert.equal(savedContext.use_defaults, false);
    assert.equal(savedContext.selected.length, 2);
    assert(savedContext.selected.every(source => source.startsWith("project/1/")));
    await capture("context");
    await contextToggle.click();
    const second = await ctx.newPage();
    await second.goto(base + "/inbox");
    const other = await eventually(async () => (await list()).find(tab => tab.client_id !== id), "second browser tab");
    assert.equal(other.name, first.name);
    const phone = await browser.newPage({viewport:{width:390,height:840}});
    await phone.goto(base + "/settings?section=agents&agent=assistant");
    await phone.locator("summary").filter({hasText:"Skills and context"}).click();
    assert.equal(await phone.getByLabel("Assistant instructions").inputValue(), savedContext.instructions);
    assert(await phone.getByLabel("Select demo from Project").isChecked());
    await phone.locator("summary").filter({hasText:"Skills and context"}).click();
    await phone.getByLabel("Browser name").fill("Phone");
    await button("Save browser", phone).click();
    const mobileTab = await eventually(async () => (await list()).find(tab => tab.name === "Phone"), "different browser name");
    assert.equal((await open(mobileTab.client_id, "inbox")).route, "/inbox");
    assert.equal((await inspect(id)).section, "assistant");
    await phone.close();
    await eventually(async () => (await list()).length === 2, "phone disconnect");
    await page.bringToFront();
    await showMenu();
    await capture("menu");
    await button("Start", menu).click();
    const setup = page.getByRole("dialog", { name: "Share microphone and audio?" });
    await setup.waitFor();
    assert.equal((await inspect(id)).dialog_open, true);
    await assert.rejects(open(id, "inbox"), /dialog is open/);
    assert(await setup.isVisible());
    await button("Cancel", setup).click();
    assert.equal((await sessions()).length, 0);
    assert.equal(await page.evaluate(() => window.tracks.length), 0);
    await page.evaluate(() => window.deny = true);
    await showMenu();
    await button("Start", menu).click();
    await button("Share audio", setup).click();
    await page.getByText("Audio sharing is off").waitFor();
    await button("Close", page.getByRole("dialog")).last().click();
    assert.equal((await sessions()).length, 0);
    await page.evaluate(() => window.deny = false);
    await showMenu();
    await button("Start", menu).click();
    await button("Share audio", setup).click();
    const assistant = await eventually(async () => (await sessions()).find(s => s.status === "running"), "running assistant");
    assert(assistant.assistantId);
    await page.waitForFunction(() => window.hearsReply());
    assert.equal(fs.readFileSync(path.join(dir, "startup"), "utf8"), "/voice call\n");
    assert(!await terminal.isVisible());
    assert.equal((await inspect(id)).audio, "sharing");
    assert.equal((await inspect(other.client_id)).audio, "off");
    await showMenu();
    await page.waitForFunction(() => window.audioFrames > 5);
    await eventually(() => fs.existsSync(path.join(dir, "input")) && fs.readFileSync(path.join(dir, "input")).some(byte => byte !== 0), "worker microphone audio");
    await button("Mute", menu).click();
    const mutedFrames = await page.evaluate(() => window.audioFrames);
    await page.waitForFunction(() => !window.tracks[0].enabled && window.hearsReply());
    assert.equal((await inspect(id)).audio, "muted");
    await capture("muted");
    assert.equal(await page.evaluate(() => window.audioFrames), mutedFrames);
    await button("Unmute", menu).click();
    await page.waitForFunction(count => window.tracks[0].enabled && window.audioFrames > count, mutedFrames);
    await page.evaluate(() => window.frontends.at(-1).close());
    await page.waitForFunction(() => window.frontends.length > 1 && window.frontends.at(-1).readyState === WebSocket.OPEN);
    await eventually(async () => (await list()).some(tab => tab.client_id === id && tab.audio === "sharing"), "control reconnect during audio");
    await button("Open terminal", menu).click();
    await terminal.locator(".xterm").waitFor();
    assert.equal((await inspect(id)).session_id, assistant.id);
    await capture("terminal");
    await button("Minimize assistant terminal").click();
    await terminal.waitFor({state:"hidden"});
    assert.equal((await inspect(id)).assistant_open, false);
    console.log("Verified settings, permission cancellation and denial, prompt, real worker audio, mute and minimized terminal.");
    const taskAgent = await open(id, "session", {session_id:agentID});
    assert.equal(taskAgent.session_id, agentID);
    assert.equal(taskAgent.tab, "agent");
    assert.equal(taskAgent.view, "session");
    const session = await open(id, "session", {session_id:shellID,fullscreen:true});
    assert.equal(session.task_id, 1);
    assert.equal(session.session_id, shellID);
    assert.equal(session.fullscreen, true);
    assert.equal((await inspect(other.client_id)).route, "/inbox");
    assert.equal((await control(id, "close")).fullscreen, false);
    await open(id, "task", {task_id:1,tab:"description"});
    assert.equal((await inspect(id)).tab, "description");
    const publish = async (id = "") => {
      const result = await page.request.post(base + "/test/publish?id=" + id);
      assert(result.ok(), await result.text());
      return result.json();
    };
    const artifact = await publish();
    const displayed = await open(id, "artifact", {artifact_id:artifact.id,fullscreen:true});
    assert.equal(displayed.artifact_id, artifact.id);
    assert.equal(displayed.revision, artifact.revision);
    assert(displayed.fullscreen);
    assert.equal(await page.locator('iframe[title="Demo"]').getAttribute("data-preview"), "loaded");
    await capture("artifact");
    const newer = await publish(artifact.id);
    assert.notEqual(newer.revision, artifact.revision);
    const refreshed = await open(id, "artifact", {artifact_id:artifact.id,fullscreen:true});
    assert.equal(refreshed.revision, newer.revision);
    assert.equal(await page.locator('iframe[title="Demo"]').getAttribute("data-preview"), "loaded");
    const broken = await publish();
    const brokenURL = "**/api/artifact-content/" + broken.id + "/**";
    await page.route(brokenURL, route => route.fulfill({ status: 404 }));
    await assert.rejects(open(id, "artifact", {artifact_id:broken.id,fullscreen:true}), /could not load the artifact preview/);
    assert.equal((await inspect(id)).fullscreen, false);
    await page.unroute(brokenURL);
    const catchUp = await open(id, "catch_up");
    assert.equal(catchUp.view, "catch_up");
    assert.equal(catchUp.message_id, messageID);
    await page.getByText("Continue the demo?", {exact:true}).first().waitFor();
    assert.equal((await control(id, "close")).catch_up, false);
    const message = await open(id, "inbox", {message_id:messageID});
    assert.equal(message.message_id, messageID);
    assert.equal(message.section, "pending");
    assert.equal((await inspect(id)).audio, "sharing");
    assert.equal((await open(id, "session", {session_id:assistant.id})).assistant_open, true);
    await control(id, "close");
    await open(id, "settings", {section:"assistant"});
    await page.getByLabel("MCP control").selectOption("interact");
    await button("Save browser").click();
    await eventually(async () => (await list()).filter(tab => tab.mode === "interact").length === 2, "permission sync");
    await open(other.client_id, "catch_up");
    const inboxPage = await inspect(other.client_id);
    assert.equal(inboxPage.message_id, messageID);
    assert(!inboxPage.controls.some(c => /Choose a response|Continue demo|Dismiss message/.test(c.label)));
    const skip = inboxPage.controls.find(c => /Skip for now/.test(c.label));
    assert(skip);
    await control(other.client_id, "click", {ref: skip.ref});
    assert.equal((await inspect(other.client_id)).message_id, undefined);
    await control(other.client_id, "close");
    const view = await inspect(id);
    assert(view.controls.length > 0);
    assert(!view.controls.some(c => ["MCP control","Browser name","Save browser","Kamacu assistant","Stop sharing microphone and audio"].includes(c.label)));
    const field = view.controls.find(c => c.label === "Find a setting");
    assert(field);
    await control(id, "focus", {ref:field.ref});
    assert(await page.getByLabel("Find a setting").evaluate(el => el === document.activeElement));
    await control(id, "fill", {ref:field.ref, value:"Assistant"});
    assert.equal(await page.getByLabel("Find a setting").inputValue(), "Assistant");
    await control(id, "press", {ref:field.ref, value:"Escape"});
    assert.equal(await page.getByLabel("Find a setting").inputValue(), "");
    const fresh = await inspect(id);
    await assert.rejects(control(id, "fill", {ref:field.ref, value:"Oops"}), /Stale control/);
    const activity = fresh.controls.find(c => c.label === "Activity");
    assert(activity);
    await control(id, "click", {ref:activity.ref});
    await page.waitForURL("**/activity");
    await assert.rejects(control(id, "click", {ref:activity.ref}), /Stale control/);
    await open(id, "automations");
    await page.setViewportSize({width:900,height:220});
    const board = await eventually(async () => (await inspect(id)).controls.find(c =>
      c.role === "select" && c.label === "Board" && c.options.includes("Project")), "board selector");
    assert.equal(board.state, "selected=All boards");
    await control(id, "scroll", {ref:board.ref,value:"bottom"});
    assert(await page.locator('select:has(option:text-is("All boards"))').evaluate(el => el.closest(".overflow-y-auto").scrollTop > 0));
    await control(id, "select", {ref:board.ref, value:"Project"});
    await page.waitForURL("**/automations?board=1");
    assert.equal((await inspect(id)).controls.find(c => c.role === "select" && c.label === "Board").state, "selected=Project");
    assert.equal((await inspect(other.client_id)).route, "/inbox");
    console.log("Verified two tabs through stdio MCP, session, updated artifact, Catch up, scoped interaction and stale references.");
    await page.setViewportSize({width:320,height:680});
    await showMenu();
    await capture("mobile");
    const bounds = await menu.boundingBox();
    assert(bounds && bounds.x >= 0 && bounds.x + bounds.width <= 320);
    await button("Stop", menu).click();
    await page.waitForFunction(() => window.tracks[0].readyState === "ended");
    await eventually(async () => (await sessions()).every(s => s.status === "exited"), "assistant stop");
    await closeMenu();
    const mobileSidebar = page.locator('[data-slot="sidebar"][data-mobile="true"]');
    assert.equal((await control(id, "sidebar", { sidebar_open: true })).sidebar_open, true);
    await mobileSidebar.waitFor();
    assert.equal((await control(id, "sidebar", { sidebar_open: false })).sidebar_open, false);
    await mobileSidebar.waitFor({state:"hidden"});
    await button("Share microphone and audio").click();
    await page.waitForFunction(() => window.tracks.at(-1).readyState === "live");
    await showMenu();
    await button("Start", menu).click();
    const resumed = await eventually(async () => (await sessions()).find(s => s.id !== assistant.id && s.status === "running"), "second start");
    assert.equal(resumed.assistantId, assistant.assistantId);
    await page.waitForFunction(() => window.hearsReply());
    // Keep the mobile call running while MCP targets another browser.
    const mobileURL = page.url();
    const frames = await page.evaluate(() => window.audioFrames);
    const tv = await browser.newPage({ viewport: { width: 960, height: 540 }, userAgent: "Android KamacuTV/1" });
    await tv.goto(base + "/global");
    const screen = await eventually(async () => (await list()).find(tab => tab.name === "Kamacu TV"), "named TV");
    assert.equal(screen.mode, "navigate");
    assert.equal(screen.sidebar_open, false);
    const phoneSidebar = (await inspect(id)).sidebar_open;
    for (const open of [true, false]) {
      const state = await control(screen.client_id, "sidebar", { sidebar_open: open });
      assert.equal(state.sidebar_open, open);
      assert.equal(state.route, "/global");
      assert.equal((await inspect(id)).sidebar_open, phoneSidebar);
      assert.equal((await inspect(screen.client_id)).sidebar_open, open);
    }
    await assert.rejects(control(screen.client_id, "click", {ref:"no"}), /navigation only/);
    const shown = await open(screen.client_id, "session", { session_id: resumed.id, fullscreen: true });
    assert.equal(shown.session_id, resumed.id);
    assert(shown.assistant_open && shown.fullscreen);
    assert.deepEqual(await tv.locator("[data-kamacu-assistant] [data-kamacu-session]").boundingBox(),
      { x: 0, y: 0, width: 960, height: 540 });
    assert.equal(await tv.locator("[data-slot=audio-controls]").count(), 0);
    const report = await open(screen.client_id, "artifact", { artifact_id: artifact.id, fullscreen: true });
    assert.equal(report.artifact_id, artifact.id);
    assert.equal(report.audio, "off");
    const tvReport = tv.frameLocator('iframe[title="Demo"]').locator("html");
    let position = 0;
    for (const value of ["down", "bottom", "up", "top"]) {
      const state = await control(screen.client_id, "scroll", { value });
      assert.equal(state.artifact_id, artifact.id);
      assert.equal(state.mode, "navigate");
      assert.equal(state.fullscreen, true);
      const [y, max] = await tvReport.evaluate(el => [scrollY, el.scrollHeight - el.clientHeight]);
      if (value === "top") assert.equal(y, 0);
      if (value === "bottom") assert.equal(y, max);
      if (value === "down") assert(y > position && y < max);
      if (value === "up") assert(y < position && y > 0);
      position = y;
    }
    await assert.rejects(control(screen.client_id, "scroll", { value: "down", ref: "no" }), /navigation only/);
    await assert.rejects(control(screen.client_id, "scroll", { value: "left" }), /invalid parameters/);
    await tv.close();
    assert.equal(page.url(), mobileURL);
    assert.equal((await inspect(id)).audio, "sharing");
    await page.waitForFunction(count => window.audioFrames > count && window.hearsReply(), frames);
    await showMenu();
    await button("Stop", menu).click();
    await eventually(async () => (await sessions()).every(s => s.status === "exited"), "second stop");
    assert.equal(await page.evaluate(() => window.tracks.at(-1).readyState), "live", "preexisting audio stays connected");
    await closeMenu();
    await button("Stop sharing microphone and audio").click();
    await page.waitForFunction(() => window.tracks.every(t => t.readyState === "ended"));
    await showMenu();
    await button("Open terminal", menu).click();
    await button("Start without audio").click();
    await eventually(async () => (await sessions()).some(s => s.status === "running"), "manual launch");
    await eventually(() => fs.readFileSync(path.join(dir, "launches"), "utf8").trim().split("\n").length === 3, "manual resume");
    assert.deepEqual(fs.readFileSync(path.join(dir, "launches"), "utf8").trim().split("\n"),
      ["--session-id", "--resume", "--resume"].map(flag => flag + " " + assistant.assistantId));
    await capture("mobile-terminal");
    assert.equal(await page.evaluate(() => window.tracks.length), 2);
    assert.equal(fs.readFileSync(path.join(dir, "startup"), "utf8"), "/voice call\n/voice call\n");
    await page.evaluate(() => { window.delayGrant = true; });
    await showMenu();
    await button("Connect audio", menu).click();
    await page.waitForFunction(() => window.grant !== undefined);
    await button("Stop", terminal).click();
    await page.evaluate(() => window.grant());
    await page.waitForFunction(() => window.tracks.length === 3 && window.tracks.every(track => track.readyState === "ended"));
    await eventually(async () => (await sessions()).every(s => s.status === "exited"), "manual stop");
    await open(id, "settings", {section:"assistant"});
    await page.getByLabel("MCP control").selectOption("off");
    await button("Save browser").click();
    await eventually(async () => !(await list()).length, "control disconnect");
    await assert.rejects(open(id, "inbox"), /disconnected/);
    await page.reload();
    await page.getByLabel("Browser name").waitFor();
    assert.equal(await page.getByLabel("MCP control").inputValue(), "off");
    assert.equal((await list()).length, 0);
    assert.deepEqual(errors, []);
    console.log("Verified assistant skills, memory, conversation resume, mobile controls, independent audio, disconnection and saved permissions.");
  } catch (error) {
    if (page) {
      await capture("failure");
      console.error(page.url(), (await page.locator("body").innerText()).slice(-900), errors);
      console.error("Connected tabs", await list());
    }
    throw error;
  } finally {
    mcp.close();
    await browser.close();
  }
}
run().catch(error => { console.error(error); process.exitCode = 1; });
