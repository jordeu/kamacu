// From the repo root after building web/. The release server, both Kamacu
// binaries, database and shell are disposable. No GitHub credentials needed.
const { chromium } = require(process.env.KAMACU_PLAYWRIGHT_PACKAGE || "playwright");
const assert = require("node:assert/strict");
const { execFileSync, spawn } = require("node:child_process");
const { createHash } = require("node:crypto");
const { once } = require("node:events");
const { mkdirSync, mkdtempSync, readFileSync, readdirSync, rmSync, writeFileSync } = require("node:fs");
const http = require("node:http");
const os = require("node:os");
const path = require("node:path");
const { setTimeout: delay } = require("node:timers/promises");

async function listen(server) {
  server.listen(0, "127.0.0.1");
  await once(server, "listening");
  return "127.0.0.1:" + server.address().port;
}

async function run() {
  const home = mkdtempSync(path.join(os.tmpdir(), "kamacu-update-"));
  const exe = path.join(home, "kamacu");
  const target = "1.10.0";
  const platform = execFileSync("go", ["env", "GOOS", "GOARCH"], { encoding: "utf8" }).trim().split("\n").join("_");
  const notes = "## Highlights\n\n- Keep your **terminal** running during a restart.\n- Pick a folder for the Scratchpad.\n\n![remote image](https://unexpected.invalid/pixel)";
  let release, broken, browser, server, base, shell, downloads = 0;
  let finishDownload;
  const gate = new Promise((resolve) => { finishDownload = resolve; });
  const releases = http.createServer(async (req, res) => {
    const { version, archive, name, digest } = release;
    if (req.url === "/latest") {
      res.setHeader("Content-Type", "application/json");
      return res.end(JSON.stringify({
        tag_name: "v" + version,
        body: notes,
        assets: [{ name, size: archive.length, digest: "sha256:" + digest }, { name: "checksums.txt" }],
      }));
    }
    if (req.url === "/v" + version + "/checksums.txt") return res.end(digest + "  " + name + "\n");
    if (req.url !== "/v" + version + "/" + name) return res.writeHead(404).end();
    // The first attempt must fail closed. Hold the second at 50% to
    // exercise the real progress display without relying on network timing.
    if (++downloads === 1) return res.end(Buffer.alloc(archive.length));
    const half = Math.ceil(archive.length / 2);
    res.write(archive.subarray(0, half));
    await gate;
    release = broken;
    res.end(archive.subarray(half));
  });
  const api = async (endpoint, body) => {
    const res = await fetch(base + "/api/" + endpoint, body ? {
      method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify(body),
    } : {});
    assert.ok(res.ok, endpoint + " returned " + res.status);
    return res.status === 204 ? undefined : res.json();
  };
  const capture = async (page, name) => {
    if (process.env.KAMACU_UPDATE_SCREENSHOTS) {
      await delay(250);
      await page.screenshot({ path: path.join(process.env.KAMACU_UPDATE_SCREENSHOTS, name + ".png") });
    }
  };
  try {
    const source = "http://" + await listen(releases);
    function build(dest, version, ...extra) {
      const flags = "-s -w -X main.version=" + version + " -X kamacu/internal/update.latestURL=" + source + "/latest -X kamacu/internal/update.downloads=" + source + "/v";
      execFileSync("go", ["build", ...extra, "-ldflags", flags, "-o", dest, "./cmd/kamacu"]);
    }
    build(exe, "1.9.9");
    const stage = path.join(home, "release");
    mkdirSync(stage);
    function pack(version) {
      const archive = execFileSync("tar", ["-czf", "-", "-C", stage, "kamacu"], { maxBuffer: 128 << 20 });
      const digest = createHash("sha256").update(archive).digest("hex");
      return { version, archive, digest, name: "kamacu_" + version + "_" + platform + ".tar.gz" };
    }
    // Embed a distinct browser script in the second build without touching
    // the checkout. A React rerender or an old cached document cannot pass.
    const index = path.resolve("web/dist/index.html");
    const fresh = path.join(home, "index.html");
    const overlay = path.join(home, "overlay.json");
    writeFileSync(fresh, readFileSync(index, "utf8").replace("</head>", "<script>window.updatedUI = true</script></head>"));
    writeFileSync(overlay, JSON.stringify({ Replace: { [index]: fresh } }));
    build(path.join(stage, "kamacu"), target, "-overlay", overlay);
    release = pack(target);
    // This later release passes --version but exits before announcing readiness.
    writeFileSync(path.join(stage, "kamacu"), '#!/bin/sh\n[ "$1" = --version ] || exit 1\necho 1.11.0\n');
    broken = pack("1.11.0");
    // Let the OS choose a free port. Even that port must survive the swap.
    server = spawn(exe, ["serve", "--addr", "127.0.0.1:0", "--db", "test db.sqlite", "--no-integration-sync"], {
      cwd: home, env: { HOME: home, PATH: "/usr/bin:/bin", LANG: "C.UTF-8" }, stdio: ["ignore", "ignore", "pipe"],
    });
    let logs = "";
    server.stderr.on("data", (data) => {
      logs += data;
      base ??= logs.match(/kamacu listening.*url=(http:\/\/127\.0\.0\.1:\d+)/)?.[1];
    });
    for (let i = 0; i < 80 && !base && server.exitCode === null; i++) await delay(100);
    assert.ok(base, "Kamacu did not start\n" + logs);
    assert.equal((await api("healthz")).version, "1.9.9");
    shell = await api("sessions", { kind: "bash" });
    const input = (message) => api("sessions/" + shell.id + "/input", { message });
    await input("export KAMACU_MARKER=preserved");
    browser = await chromium.launch({ executablePath: process.env.KAMACU_BROWSER_EXECUTABLE });
    const context = await browser.newContext({ viewport: { width: 1280, height: 800 } });
    context.setDefaultTimeout(15_000);
    const page = await context.newPage();
    const errors = [];
    page.on("pageerror", (e) => errors.push(e.message));
    page.on("request", (req) => { if (req.url().includes("unexpected.invalid")) errors.push("remote image requested"); });
    const button = (name) => page.getByRole("button", { name, exact: true });
    const url = base + "/terminal?test=update";
    await page.goto(url);
    assert.equal(await page.evaluate(() => window.updatedUI), undefined);
    await page.getByText("Kamacu 1.10.0 is available").waitFor();
    await page.getByText("Keep your terminal running during a restart.", { exact: true }).waitFor();
    await capture(page, "notice");
    await page.getByRole("button", { name: /What’s new/ }).click();
    const dialog = page.getByRole("dialog");
    await dialog.getByText("Pick a folder for the Scratchpad.").waitFor();
    assert.equal(downloads, 0);
    await capture(page, "notes");
    await page.keyboard.press("Escape");
    await button("Update").click();
    await dialog.getByText(/SHA-256 verification/).waitFor();
    assert.equal((await api("healthz")).version, "1.9.9");
    await capture(page, "failure");
    await button("Try again").click();
    await dialog.getByText("50%").waitFor();
    await capture(page, "progress");
    // A tab opened mid-download can follow the existing job. Closing it
    // must not interrupt the transfer or start a separate installation.
    const observer = await context.newPage();
    const posts = [];
    observer.on("request", (req) => {
      if (req.url() === base + "/api/update" && req.method() === "POST") posts.push(req.url());
    });
    await observer.goto(base + "/settings");
    await observer.getByRole("button", { name: "View progress" }).click();
    await observer.getByRole("dialog").getByText("50%").waitFor();
    await observer.close();
    assert.deepEqual(posts, []);
    assert.equal(downloads, 2);
    await page.setViewportSize({ width: 360, height: 710 });
    assert.ok(await dialog.evaluate((el) => el.scrollWidth <= el.clientWidth));
    await capture(page, "phone");
    // Record short-lived steps at render time. A fast local restart can
    // move through more than one step between Playwright's own polls.
    await dialog.evaluate((el) => {
      window.updateSteps = [];
      new MutationObserver(() => {
        const step = el.querySelector('[aria-current="step"]')?.textContent;
        if (step && window.updateSteps.at(-1) !== step) window.updateSteps.push(step);
      }).observe(el, { attributes: true, subtree: true, attributeFilter: ["aria-current"] });
    });
    const reloaded = page.waitForEvent("load");
    finishDownload();
    await page.getByRole("dialog", { name: "Done" }).waitFor();
    assert.deepEqual(await page.evaluate(() => window.updateSteps), [
      "Verify the download", "Replace the binary", "Restart Kamacu", "Wait for Kamacu to be ready",
    ]);
    await capture(page, "done");
    await reloaded;
    assert.equal(await page.evaluate(() => window.updatedUI), true);
    assert.equal(page.url(), url);
    await button("New terminal").waitFor();
    assert.equal((await api("healthz")).version, target);
    assert.equal(execFileSync(exe, ["--version"], { encoding: "utf8" }).trim(), target);
    assert.equal(server.exitCode, null, "original serve PID exited");
    assert.equal(server.signalCode, null);
    assert.equal(downloads, 2);
    await page.getByText("Kamacu 1.11.0 is available").waitFor();
    await capture(page, "phone-notice");
    await button("Update").click();
    await dialog.getByText(/Version 1.10.0 is running/).waitFor();
    assert.equal((await api("healthz")).version, target);
    assert.equal(execFileSync(exe, ["--version"], { encoding: "utf8" }).trim(), target);
    assert.equal(server.exitCode, null, "rollback exited the original serve PID");
    assert.equal(downloads, 3);
    assert.ok(!readdirSync(home).some((file) => file.startsWith(".kamacu-update-")));
    const restored = await api("sessions/" + shell.id);
    assert.equal(restored.status, "running");
    assert.equal(restored.createdAt, shell.createdAt);
    await input('echo "$KAMACU_MARKER" > "$HOME/marker"');
    for (let i = 0; i < 50 && !readdirSync(home).includes("marker"); i++) await delay(100);
    assert.equal(readFileSync(path.join(home, "marker"), "utf8").trim(), "preserved");
    assert.deepEqual(errors, []);
    console.log("Verified release notes, checksum failure, retry, progress, restart, fresh browser code, rollback and live terminal.");
  } finally {
    finishDownload();
    await browser?.close();
    if (shell) await api("sessions/" + shell.id + "/stop", {}).catch(() => {});
    if (server && server.exitCode === null && server.signalCode === null) {
      const stopped = once(server, "close");
      server.kill("SIGTERM");
      await stopped;
    }
    releases.close();
    rmSync(home, { recursive: true, force: true });
  }
}

run().catch((err) => { console.error(err); process.exitCode = 1; });
