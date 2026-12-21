// Invoked by TestBrowserAudio. The UI, WebSocket and private PipeWire
// devices are real. Chromium gets only a generated microphone signal.
const { chromium } = require(process.env.KAMACU_PLAYWRIGHT_PACKAGE || "playwright");
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const [base, dir, ...ids] = process.argv.slice(2);

function microphone() {
  const file = path.join(dir, "test.wav");
  const count = 48000 * 20;
  const wav = Buffer.alloc(44 + count * 2);
  wav.write("RIFF");
  wav.writeUInt32LE(wav.length - 8, 4);
  wav.write("WAVEfmt ", 8);
  wav.writeUInt32LE(16, 16);
  wav.writeUInt16LE(1, 20);
  wav.writeUInt16LE(1, 22);
  wav.writeUInt32LE(48000, 24);
  wav.writeUInt32LE(96000, 28);
  wav.writeUInt16LE(2, 32);
  wav.writeUInt16LE(16, 34);
  wav.write("data", 36);
  wav.writeUInt32LE(count * 2, 40);
  for (let i = 0; i < count; i++) wav.writeInt16LE(Math.round(10000 * Math.sin(2 * Math.PI * 660 * i / 48000)), 44 + 2 * i);
  fs.writeFileSync(file, wav);
  return file;
}

async function run() {
  const browser = await chromium.launch({
    executablePath: process.env.KAMACU_BROWSER_EXECUTABLE,
    args: ["--use-fake-device-for-media-stream", "--use-fake-ui-for-media-stream",
      "--use-file-for-fake-audio-capture=" + microphone(), "--mute-audio", "--disable-background-networking"],
    env: { ...process.env, PIPEWIRE_REMOTE: "no-physical-devices", PULSE_SERVER: "unix:" + dir + "/no-pulse" },
  });
  const errors = [];
  let page;
  try {
    // The test server uses Go's ephemeral loopback certificate.
    const ctx = await browser.newContext({ viewport: { width: 1360, height: 860 }, hasTouch: true, ignoreHTTPSErrors: true });
    ctx.setDefaultTimeout(5000);
    ctx.on("page", p => p.on("pageerror", e => errors.push(e.message)));
    await ctx.route("**/*", async route => {
      const {pathname, origin} = new URL(route.request().url());
      if (origin !== base) return route.abort();
      if (!pathname.startsWith("/api/") || pathname.startsWith("/api/audio")) return route.continue();
      const fixtures = {
        "/api/pending": {id:"",state:"idle",items:[]},
        "/api/sessions": ids.map((id,i) => ({id,kind:"agent",status:"running",label:"Call "+(i+1),createdAt:"2026-01-01T10:00:00Z"})),
        "/api/workspaces": [{id:1,name:"Work"}],
        "/api/projects": [{id:1,name:"Kamacu",workspace_id:1,icon_letters:"KA",icon_color:"blue"}],
        "/api/agents/status": ids.map((sessionId,i) => ({sessionId, projectId:1, projectName:"Kamacu", taskId:i+1, taskTitle:"Call " + (i+1), source:"manual", status:"working", live:true})),
        "/api/inbox": {items:[], pending_count:0, has_more:false},
        "/api/monitor": {profiles:[],default_profile_id:null,workspaces:[],usage:{}},
        "/api/notifications/status": {pending_count:0,processing:null},
        "/api/automations/activity": {items:[],has_more:false},
        "/api/worktrees": {counts:{total:0,orphaned:0},projects:[]},
        "/api/settings": Object.fromEntries(["worktree_base","shell","branch_template","done_session_ttl","github_integration","pr_review_seed"].map(k=>[k,{value:"",default:"",source:"default"}])),
      };
      return route.fulfill({ json: fixtures[pathname] || [] });
    });
    await ctx.addInitScript(() => {
      if (!navigator.mediaDevices) return; // about:blank before first navigation
      window.tracks = [];
      window.audioContexts = [];
      const open = navigator.mediaDevices.getUserMedia.bind(navigator.mediaDevices);
      navigator.mediaDevices.getUserMedia = async constraints => {
        if (window.deny) throw new DOMException("Test", "NotAllowedError");
        if (window.pending) await new Promise(resolve => window.grantPermission = resolve);
        const stream = await open(constraints);
        window.tracks.push(...stream.getAudioTracks());
        return stream;
      };
      const connect = AudioWorkletNode.prototype.connect;
      AudioWorkletNode.prototype.connect = function (...args) {
        const analyser = this.context.createAnalyser();
        analyser.fftSize = 4096;
        analyser.smoothingTimeConstant = 0;
        window.meter = analyser;
        window.audioContexts.push(this.context);
        connect.call(this, analyser);
        return connect.apply(this, args);
      };
      window.hears = (freq) => {
        const values = new Float32Array(window.meter.frequencyBinCount);
        window.meter.getFloatFrequencyData(values);
        const n = Math.round(freq * 4096 / 48000);
        return Math.max(...values.slice(n - 2, n + 3)) > -42;
      };
    });
    page = await ctx.newPage();
    await page.addInitScript(() => {
      // Count locks across all controls without changing the host's power settings.
      window.screenLocks = [];
      Object.defineProperty(navigator, "wakeLock", { value: {
        async request(type) {
          if (type !== "screen") throw new Error("Expected a screen lock");
          const lock = new EventTarget();
          lock.released = false;
          lock.release = async () => {
            lock.released = true;
            lock.dispatchEvent(new Event("release"));
          };
          window.screenLocks.push(lock);
          return lock;
        },
      } });
    });
    const button = (name, p = page) => p.getByRole("button", {name, exact:true});
    const share = "Share microphone and audio";
    const stop = "Stop sharing microphone and audio";
    const screen = "Keep screen on while sharing";
    const toolbar = page.getByRole("group", {name:"Terminal controls"});
    const bar = page.getByRole("region", {name:"Agent sessions"});
    const details = scope => button("Audio details · 2 listening", scope);
    const liveStatus = scope => details(scope).locator('[aria-live="polite"]');
    await page.goto(base + "/terminal");
    await page.getByRole("button",{name:"Call 1 running"}).click();
    assert.equal(await button(screen, toolbar).getAttribute("aria-pressed"), "false");
    await button(share, toolbar).click();
    const keepOn = page.getByRole("checkbox", { name: /Keep screen on/ });
    assert.equal(await keepOn.isChecked(), false);
    await keepOn.check();
    await button("Cancel").click();
    assert.equal(await page.evaluate(() => window.tracks.length), 0);
    assert.equal(await button(screen, bar).getAttribute("aria-pressed"), "false");
    await page.evaluate(() => window.deny = true);
    await button("Share audio", bar).click();
    await keepOn.check();
    await button("Share audio").click();
    await page.getByText(/Microphone access was denied/).waitFor();
    await page.getByRole("dialog").getByRole("button",{name:"Close",exact:true}).last().click();
    await page.evaluate(() => { window.deny = false; window.pending = true; });
    await button("Share audio", bar).click();
    await button("Share audio").click();
    await page.waitForFunction(() => window.grantPermission);
    await button("Cancel audio sharing", toolbar).click();
    await page.evaluate(() => { window.pending = false; window.grantPermission(); });
    await page.waitForFunction(() => window.tracks.length === 1 && window.tracks[0].readyState === "ended");
    assert.equal((await (await page.request.get(base + "/api/audio")).json()).busy, false);
    assert.equal(await page.evaluate(() => window.screenLocks.length), 0, "No lock before sharing connects");
    await button(screen, toolbar).click();

    const capture = async name => {
      if (process.env.KAMACU_AUDIO_SCREENSHOTS) await page.screenshot({path:path.join(process.env.KAMACU_AUDIO_SCREENSHOTS,name+".png"),animations:"disabled"});
    };
    await button(share, toolbar).click();
    await page.getByRole("checkbox", { name: /Include sessions/ }).check();
    await capture("setup");
    await button("Share audio").click();
    await button(stop, toolbar).waitFor();
    await page.request.post(base + "/test/open");
    const verifyActive = async () => {
      await details(bar).waitFor();
      await page.waitForFunction(() => window.hears(500) && window.hears(1000));
      await page.waitForFunction(async () => (await (await fetch("/test/levels")).json()).every(level => level > 500));
    };
    const verifyReleased = async n => {
      await page.waitForFunction(n => window.tracks.length === n && window.tracks.every(t => t.readyState === "ended") &&
        window.audioContexts.every(c => c.state === "closed") && window.screenLocks.every(lock => lock.released), n);
      await page.waitForFunction(async () => (await (await fetch("/test/levels")).json()).every(level => level === 0));
    };
    const verifyHeld = async scope => {
      await scope.getByRole("button", { name: screen, pressed: true, description: "Keeping the screen on." }).waitFor();
      assert.equal(await page.evaluate(() => window.screenLocks.filter(lock => !lock.released).length), 1);
    };
    await verifyActive();
    assert.equal(await page.evaluate(() => window.screenLocks.length), 0, "Sharing alone never requests a lock");
    await button(screen, bar).click();
    await verifyHeld(toolbar);
    assert.equal(await liveStatus(bar).count(), 1);
    assert.equal(await liveStatus(toolbar).count(), 0, "Only the sessions bar announces audio status in normal view");
    await capture("sharing");
    await button("Full screen terminal").click();
    await button("Exit full screen").waitFor();
    await button(stop, toolbar).waitFor();
    assert.equal(await liveStatus(toolbar).count(), 1, "The terminal announces audio status in full screen");
    await details(toolbar).click();
    await page.getByRole("dialog").getByText("Call 1",{exact:true}).waitFor();
    await page.getByRole("dialog").getByRole("button",{name:"Close",exact:true}).click();
    await capture("fullscreen");
    await page.setViewportSize({width:320,height:844});
    const verifyHeader = async () => {
      assert(await toolbar.evaluate(el => el.parentElement.scrollWidth <= el.parentElement.clientWidth &&
        el.clientHeight === el.querySelector("button").offsetHeight),
        "All terminal actions fit in one row while sharing on a narrow phone");
    };
    await verifyHeld(toolbar);
    await verifyHeader();
    await capture("mobile-fullscreen");
    await button(screen, toolbar).tap();
    await page.waitForFunction(() => window.screenLocks.every(lock => lock.released));
    await page.waitForFunction(() => window.tracks.at(-1).readyState === "live");
    await button(screen, toolbar).tap();
    await verifyHeld(toolbar);
    await button("Exit full screen").click();
    await button("Full screen terminal", toolbar).waitFor();
    await capture("mobile-terminal");
    await verifyHeader();
    await button(stop, toolbar).click();
    await verifyReleased(2);
    await button(share, bar).click();
    await verifyActive();
    await verifyHeld(bar);
    const second = await ctx.newPage();
    await second.addInitScript(() => Object.defineProperty(navigator, "wakeLock", { value: undefined }));
    await second.goto(base + "/terminal");
    assert(await button(screen, second).isDisabled(), "A saved preference cannot enable an unsupported browser");
    assert.match(await button(screen, second).getAttribute("title"), /doesn’t support/);
    await button("Share audio", second).click();
    await second.getByText(/Another tab or device is sharing audio/).waitFor();
    assert.equal(await second.evaluate(() => window.tracks.length), 0);
    await second.close();
    await page.getByRole("link", {name:"Activity",exact:true}).last().click();
    await verifyActive();
    for (const width of [320, 360, 390]) {
      await page.setViewportSize({width,height:844});
      const bounds = await button("What's pending?").boundingBox();
      assert(bounds && bounds.x + bounds.width <= width, "All session-bar actions fit at width " + width);
      assert(await bar.getByRole("button", {name:/^Active agent sessions/}).evaluate(el =>
        el.clientWidth >= 44 && el.scrollWidth <= el.clientWidth), "Session count fits at width " + width);
    }
    await capture("mobile");
    await details(bar).click();
    for (const title of ["Call 1","Call 2"]) await page.getByRole("dialog").getByText(title,{exact:true}).waitFor();
    await capture("details");
    await button("Stop sharing").click();
    await verifyReleased(3);
    await button(share).click();
    await verifyActive();
    await page.evaluate(() => window.tracks.at(-1).dispatchEvent(new Event("ended")));
    await page.getByText(/Microphone access ended/).waitFor();
    await verifyReleased(4);
    await page.getByRole("dialog").getByRole("button",{name:"Close",exact:true}).last().click();
    await button(share).click();
    await verifyActive();
    await page.request.post(base + "/test/drop");
    await verifyReleased(5);
    await page.getByText("Audio sharing is off").waitFor();
    await page.reload();
    await button(share).waitFor();
    assert.equal(await page.evaluate(() => window.tracks.length), 0);
    assert.equal(await button(screen).getAttribute("aria-pressed"), "true");
    assert.equal(await page.evaluate(() => window.screenLocks.length), 0, "Reload remembers the choice but leaves the screen free");
    assert.deepEqual(errors, []);
    console.log("Verified microphone permissions, opt-in screen wake lock, two-way audio for both workers, tab ownership, navigation, stop, disconnect and reload");
  } catch (error) {
    if (page) console.error("Page", (await page.locator("body").innerText()).slice(-950), errors);
    throw error;
  } finally { await browser.close(); }
}

run().catch(error => { console.error(error); process.exitCode = 1; });
