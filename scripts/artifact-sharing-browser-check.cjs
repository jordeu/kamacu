// TestArtifactSharingBrowser supplies local-only test servers and a demo page.
// With a viewer fixture we also open the link in a fresh guest context.
const { chromium, firefox, webkit } = require(process.env.KAMACU_PLAYWRIGHT_PACKAGE || "playwright");
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const os = require("node:os");
const { execFileSync } = require("node:child_process");

(async () => {
  const [, , base, viewer, inbox, mode] = process.argv;
  const custom = mode === "custom";
  const host = custom ? "share.example:8443" : "kamacu.dev";
  const engine = { chromium, firefox, webkit }[process.env.KAMACU_BROWSER_ENGINE || "chromium"];
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), "kamacu-sharing-"));
  const browser = await engine.launch({
    executablePath: process.env.KAMACU_BROWSER_EXECUTABLE,
    args: engine === chromium ? ["--no-sandbox"] : [],
  });
  const errors = [];
  const page = await browser.newPage({ viewport: { width: 1360, height: 900 } });
  page.setDefaultTimeout(12_000);
  page.on("pageerror", e => { errors.push(e.message); console.error(e.stack); });
  const screenshot = async name => {
    if (process.env.KAMACU_ARTIFACT_SCREENSHOTS) await page.screenshot({
      path: path.join(process.env.KAMACU_ARTIFACT_SCREENSHOTS, mode + "-" + name + ".png"),
      mask: [page.getByLabel("Share URL"), page.getByLabel("Verification code")],
    });
  };
  try {
    let uploads = 0;
    const task = { id: 1, project_id: 1, title: "Test", description: "", status: "todo", position: 0, source: "manual", worktree_path: null };
    await page.route("**/api/**", async route => {
      const p = new URL(route.request().url()).pathname;
      if (p.endsWith("/shares") && route.request().method() === "POST") uploads++;
      if (p.includes("artifact")) return route.continue();
      const settings = Object.fromEntries(["worktree_base", "shell", "branch_template", "done_session_ttl", "github_integration", "pr_review_seed"]
        .map(key => [key, { value: "", default: "" }]));
      const replies = {
        "/api/workspaces": [{ id: 1, name: "Home", is_default: true }],
        "/api/projects": [{ id: 1, name: "Kamacu", description: "", agent_id: 1, workspace_id: 1, repo_path: "/tmp/example", icon_letters: "KA", icon_color: "blue" }],
        "/api/agents": [{ id: 1, name: "Test", engine: "custom", command: "test" }],
        "/api/tasks/1": task,
        "/api/projects/1/tasks": [task],
        "/api/inbox": { items: [], pending_count: 0, has_more: false },
        "/api/inbox-agent/config": { profile_id: null, revision: 1, rules: [] },
        "/api/automations/activity": { items: [], has_more: false },
        "/api/notifications/status": { pending_count: 0, processing: null },
        "/api/notifications/rules": [{ id: "rules", revision: 1, status: "active", rules: [] }],
        "/api/worktrees": { counts: { total: 0, orphaned: 0 }, projects: [] },
        "/api/monitor": { profiles: [], default_profile_id: null, workspaces: [], usage: {} },
        "/api/settings": settings,
        "/api/global": { root_path: "", root_exists: false, live: { agent: 0, bash: 0, tmux: 0 }, agent: { id: 1, engine: "custom", name: "Test" } },
      };
      return route.fulfill({ json: replies[p] ?? [] });
    });
    fs.mkdirSync(path.join(dir, "assets"));
    fs.writeFileSync(path.join(dir, "index.html"), `<!doctype html>
      <link rel="stylesheet" href="assets/page.css"><h1>Kamacu sharing test</h1>
      <img src="assets/icon.svg"><script type="module" src="assets/main.js"></script>`);
    fs.writeFileSync(path.join(dir, "assets/page.css"), "h1{color:rgb(12,34,56)}");
    fs.writeFileSync(path.join(dir, "assets/icon.svg"), '<svg xmlns="http://www.w3.org/2000/svg" width="12" height="10"><circle cx="5" cy="5" r="5"/></svg>');
    fs.writeFileSync(path.join(dir, "assets/data.json"), '{"message":"loaded"}');
    fs.writeFileSync(path.join(dir, "assets/main.js"), `
      try { parent.document.body.dataset.escape = "yes"; } catch { document.body.dataset.opaque="yes"; }
      try { localStorage.setItem("test","no"); } catch { document.body.dataset.sandbox="yes"; }
      fetch("${base}/api/tasks/1").catch(() => document.body.dataset.local="blocked");
      fetch("./assets/data.json").then(r=>r.json()).then(data=>document.body.dataset.ready=data.message);`);
    const bytes = execFileSync("tar", ["-czf", "-", "-C", dir, "index.html", "assets"]);
    const headers = { "X-Kamacu-Token": "test-token" };
    const session = await (await fetch(base+"/api/tasks/1/artifact-uploads", {
      method: "POST", headers, body: JSON.stringify({ title: "Holiday card", filename: "demo.tar.gz", size_bytes: bytes.length }),
    })).json();
    assert.equal((await fetch(base+session.upload_url, { method: "PUT", headers: session.headers, body: bytes })).status, 204);
    const finalize = async upload => {
      const response = await fetch(base+"/api/tasks/1/artifact-uploads/"+upload.upload_id+"/finalize", { method: "POST", headers });
      assert.equal(response.status, 200);
      return response.json();
    };
    const artifact = await finalize(session);
    const replace = async text => {
      fs.writeFileSync(path.join(dir, "index.html"), `<!doctype html><h1>${text}</h1><img src="assets/icon.svg">`);
      const data = execFileSync("tar", ["-czf", "-", "-C", dir, "index.html", "assets"]);
      const upload = await (await fetch(base+"/api/tasks/1/artifacts/"+artifact.id+"/uploads", {
        method: "POST", headers, body: JSON.stringify({ filename: "next.tar.gz", size_bytes: data.length }),
      })).json();
      assert.equal((await fetch(base+upload.upload_url, { method: "PUT", headers: upload.headers, body: data })).status, 204);
      const result = await finalize(upload);
      assert.equal(result.id, artifact.id);
      assert.notEqual(result.revision, artifact.revision);
    };
    const goToShare = async () => {
      await page.goto(base+"/projects/1/tasks/1");
      await page.getByRole("tab", { name: "Holiday card", exact: true }).click();
      await page.getByRole("button", { name: "Share", exact: true }).click();
    };
    await goToShare();
    await page.getByText("Sign in to kamacu.dev", { exact: true }).waitFor();
    assert.equal(await page.getByRole("button", { name: "Create link" }).count(), 0);
    if (custom) {
      await page.getByRole("link", { name: "Change cloud server" }).click();
      const field = page.getByLabel("Cloud server URL");
      assert.equal(await field.inputValue(), "https://kamacu.dev");
      await field.fill("http://share.example");
      assert.equal(await page.getByRole("button", { name: "Send code" }).count(), 0);
      await page.getByRole("button", { name: "Save server" }).click();
      await page.getByText(/enter an HTTPS server URL/).waitFor();
      await field.fill("https://SHARE.example:8443/");
      await page.getByRole("button", { name: "Save server" }).click();
      await page.getByText("Sign in to "+host, { exact: true }).waitFor();
      assert.equal(await field.inputValue(), "https://"+host);
      await page.reload();
      await page.getByText("Sign in to "+host, { exact: true }).waitFor();
      await page.locator("#artifact-sharing").scrollIntoViewIfNeeded();
      await screenshot("server");
    }
    await screenshot("signin");
    await page.setViewportSize({ width: 360, height: 720 });
    await page.getByLabel("Email address").fill("creator@example.org");
    await page.getByRole("button", { name: "Send code" }).click();
    await page.getByLabel("Verification code").waitFor();
    await screenshot("code-mobile");
    if (!custom) assert.ok(await page.getByRole("dialog").evaluate(node => node.scrollWidth <= node.clientWidth));
    const code = await (await fetch(inbox)).text();
    assert.match(code, /^[0-9]{8}$/);
    await page.getByLabel("Verification code").fill(code === "00000000" ? "99999999" : "00000000");
    await page.getByRole("button", { name: "Verify and sign in" }).click();
    await page.getByText(/the code is incorrect or expired/).waitFor();
    await page.getByLabel("Verification code").fill(code);
    await page.getByLabel("Verification code").press("Enter");
    if (custom) {
      await page.getByText("Active links", { exact: true }).waitFor();
      assert.ok(await page.getByLabel("Cloud server URL").isDisabled());
    } else {
      await page.getByText("Share on "+host, { exact: true }).waitFor();
      await page.getByText("0 of 1 links in use").waitFor();
      assert.equal(await page.getByLabel("Share URL").count(), 0);
      await screenshot("create-mobile");
      await page.keyboard.press("Escape");
    }
    assert.equal(uploads, 0);
    await page.setViewportSize({ width: 1360, height: 900 });
    await goToShare();
    await page.getByText("Share on "+host, { exact: true }).waitFor();
    const follow = page.getByRole("switch", { name: "Automatic updates", exact: true });
    assert.equal(await follow.getAttribute("aria-checked"), "true");
    if (custom) await follow.click();
    await page.getByRole("button", { name: "Create link" }).click();
    const url = new URL(await page.getByLabel("Share URL").inputValue());
    assert.equal(url.origin, "https://"+host);
    assert.equal(url.hash.length, 44);
    assert.equal(uploads, 1);
    // Stub clipboard in this tab only. Never write the test secret to the
    // user's host clipboard.
    const copy = async () => {
      await page.evaluate(() => Object.defineProperty(navigator, "clipboard", {configurable: true, value: {writeText: async value => window.clip = value}}));
      await page.getByRole("button", { name: "Copy link", exact: true }).click();
      await page.getByRole("button", { name: "Copied" }).waitFor();
      assert.ok(await page.evaluate(value => window.clip === value, url.href));
    };
    await copy();
    await page.getByText("Current revision").waitFor();
    await screenshot("sharing-dialog");
    await page.setViewportSize({ width: 360, height: 720 });
    await page.waitForFunction(() => {
      const box = document.querySelector('[role="dialog"]').getBoundingClientRect();
      return box.left >= 8 && box.right <= innerWidth - 8;
    });
    await screenshot("sharing-mobile");
    assert.ok(await page.getByRole("dialog").evaluate(node => node.scrollWidth <= node.clientWidth));

    let guest, asset;
    if (viewer) {
      // A separate browser context has no Kamacu state. Substitute only the
      // TLS loopback origin for the deployment URL and keep the actual fragment.
      guest = await browser.newPage({ ignoreHTTPSErrors: true, viewport: { width: 390, height: 750 } });
      guest.setDefaultTimeout(12_000);
      const seen = [];
      guest.on("request", r => seen.push(r.url()));
      guest.on("pageerror", e => errors.push(e.message));
      await guest.goto(viewer+url.pathname+url.hash);
      const frame = guest.frameLocator("iframe");
      await frame.locator('body[data-ready="loaded"][data-opaque="yes"][data-sandbox="yes"][data-local="blocked"]').waitFor();
      assert.equal(await frame.locator("h1").evaluate(n => getComputedStyle(n).color), "rgb(12, 34, 56)");
      assert.equal(await frame.locator("img").evaluate(n => n.naturalWidth), 12);
      assert.ok(seen.length >= 7 && seen.every(req => req.startsWith(viewer+"/") && !req.includes(url.hash.slice(1))));
      asset = seen.find(req => req.endsWith("/assets/main.js"));
      assert.ok(asset);
    }
    await page.keyboard.press("Escape");
    await goToShare();
    const multiple = custom && !!viewer;
    if (!multiple) {
      await page.getByText(/Sharing limit reached/).waitFor();
      assert.equal(await page.getByRole("button", { name: "Create new link" }).count(), 0);
    }
    assert.equal(await page.getByLabel("Share URL").count(), 0);
    await copy();
    const toggle = page.getByRole("switch", { name: /^Auto-update link / });
    assert.equal(await toggle.getAttribute("aria-checked"), String(!custom));
    await page.keyboard.press("Escape");
    assert.equal(uploads, 1);
    if (!custom) {
      await replace("Second edition");
      await goToShare();
      await page.getByText("Current revision", { exact: true }).waitFor();
      if (guest) {
        await guest.reload();
        await guest.frameLocator("iframe").getByText("Second edition").waitFor();
        assert.equal((await guest.request.get(asset)).status(), 404);
      }
      await toggle.click();
      await page.locator('[aria-label^="Auto-update link "][aria-checked="false"]').waitFor();
      await page.keyboard.press("Escape");
    }
    await replace("Manual edition");
    await goToShare();
    await page.getByText("Earlier revision").waitFor();
    await screenshot("manual-update");
    if (guest) {
      await guest.reload();
      await guest.frameLocator("iframe").getByText(custom ? "Kamacu sharing test" : "Second edition").waitFor();
    }
    if (multiple) {
      // Create an independent second URL for the new version. The original
      // must still show the previous version until the explicit update.
      await page.getByRole("button", { name: "Create new link" }).click();
      const second = new URL(await page.getByLabel("Share URL").inputValue());
      assert.ok(second.hash !== url.hash);
      const other = await browser.newPage({ ignoreHTTPSErrors: true });
      await other.goto(viewer+second.pathname+second.hash);
      await other.frameLocator("iframe").getByText("Manual edition").waitFor();
      await guest.reload();
      await guest.frameLocator("iframe").getByText("Kamacu sharing test").waitFor();
      const latest = page.getByRole("listitem").filter({ hasText: "Current revision" });
      await latest.getByRole("button", { name: /^Revoke link / }).click();
      await latest.getByRole("button", { name: "Revoke link", exact: true }).click();
      await page.getByText("Current revision", { exact: true }).waitFor({ state: "hidden" });
      await other.reload();
      await other.getByText("This link is incomplete or has been revoked.").waitFor();
      await other.close();
    }
    await page.getByRole("button", { name: "Update link", exact: true }).click();
    await page.getByRole("button", { name: "Update now" }).click();
    await page.getByText("Current revision", { exact: true }).waitFor();
    assert.equal(await toggle.getAttribute("aria-checked"), "false");
    await copy();
    if (guest) {
      await guest.reload();
      await guest.frameLocator("iframe").getByText("Manual edition").waitFor();
      assert.equal((await guest.request.get(asset)).status(), 404);
    }
    await page.keyboard.press("Escape");
    await page.goto(base+"/settings?section=workspace#artifact-sharing");
    await page.getByText("Active links", { exact: true }).waitFor();
    await page.getByText(multiple ? "1 / 2" : "1 / 1", { exact: true }).waitFor();
    await copy();
    await page.locator("#artifact-sharing").scrollIntoViewIfNeeded();
    await screenshot("settings-mobile");
    assert.ok(await page.locator("#artifact-sharing").evaluate(node => node.scrollWidth <= node.clientWidth));
    await page.setViewportSize({ width: 1360, height: 900 });
    await page.locator("#artifact-sharing").scrollIntoViewIfNeeded();
    await screenshot("settings");
    await page.getByRole("button", { name: /^Revoke link / }).click();
    await page.getByRole("button", { name: "Revoke link", exact: true }).click();
    await page.getByText("No active links.").waitFor();
    if (guest) {
      assert.equal((await guest.request.get(asset)).status(), 404);
      await guest.reload();
      await guest.getByText("This link is incomplete or has been revoked.").waitFor();
      assert.equal(await guest.locator("iframe").count(), 0);
    }
    await page.getByText(multiple ? "0 / 2" : "0 / 1", { exact: true }).waitFor();
    await page.getByRole("button", { name: "Sign out", exact: true }).click();
    await page.getByLabel("Email address").waitFor();
    if (custom) {
      if (!viewer) await page.getByText(/signed out locally/).waitFor();
      await page.getByRole("button", { name: "Use kamacu.dev" }).click();
      await page.getByText("Sign in to kamacu.dev", { exact: true }).waitFor();
      assert.equal(await page.getByLabel("Cloud server URL").inputValue(), "https://kamacu.dev");
    }
    await goToShare();
    await page.getByText("Sign in to kamacu.dev", { exact: true }).waitFor();
    assert.equal(await page.getByText("creator@example.org", { exact: true }).count(), 0);
    assert.equal(uploads, multiple ? 2 : 1);
    assert.deepEqual(errors, []);
  } finally {
    await browser.close();
    fs.rmSync(dir, { recursive: true, force: true });
  }
})().catch(err => { console.error(err); process.exitCode = 1; });
