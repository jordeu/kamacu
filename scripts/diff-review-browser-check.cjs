// Run through TestDiffReviewBrowser. Its worktree and terminal are disposable.
const { chromium } = require(process.env.KAMACU_PLAYWRIGHT_PACKAGE || "playwright");
const assert = require("node:assert/strict");
const { once } = require("node:events");
const fs = require("node:fs");
const path = require("node:path");

(async () => {
  const browser = await chromium.launch({
    executablePath: process.env.KAMACU_BROWSER_EXECUTABLE,
    args: ["--no-sandbox"],
  });
  const page = await browser.newPage({ hasTouch: true, viewport: { width: 1600, height: 960 } });
  page.setDefaultTimeout(5000);
  const errors = [];
  const axe = process.env.KAMACU_AXE_SCRIPT;
  const issues = [];
  const file = (name) => path.join(process.argv[3], name);
  const shot = async (name) => {
    // Inspect the settled dialog, after any opacity/scale transitions.
    if (axe && name !== "failure" && name !== "search") {
      await page.evaluate(() =>
        Promise.all(
          document
            .getAnimations()
            .filter((a) => a.effect?.getTiming().iterations !== Infinity)
            .map((a) => a.finished.catch(() => {})),
        ),
      );
      const failures = await page.evaluate(async () => {
        const { violations } = await window.axe.run(document, {
          runOnly: {
            type: "tag",
            values: ["wcag2a", "wcag2aa", "wcag21a", "wcag21aa", "wcag22aa"],
          },
          resultTypes: ["violations"],
        });
        return violations.map((v) => [v.id, v.nodes[0].target, v.nodes[0].failureSummary]);
      });
      if (failures.length) issues.push([name, failures]);
    }
    if (process.env.KAMACU_DIFF_SHOTS) {
      await page.screenshot({
        path: path.join(process.env.KAMACU_DIFF_SHOTS, name + ".png"),
        animations: "disabled",
      });
    }
  };
  const button = (name) => page.getByRole("button", { name, exact: typeof name === "string" });
  const tab = (name) => page.getByRole("tab", { name, exact: true }).click();
  const group = (name) => button(new RegExp("^" + name + ","));
  const section = (name) => page.locator(`[data-diff-anchor="${name}"]`);
  const paths = () =>
    page.locator(".diff-section").evaluateAll((nodes) => nodes.map((n) => n.dataset.diffAnchor));
  const counts = () => page.locator(".diff-types button span").allTextContents();
  const fullscreen = button("Full screen diff");
  const exitFullscreen = button("Exit full screen");
  const review = page.locator(".diff-review");
  const assertFullscreen = async () => {
    const dialog = page.getByRole("dialog", { name: "Diff", exact: true });
    assert.deepEqual(await dialog.boundingBox(), { x: 0, y: 0, ...page.viewportSize() });
    assert.ok(await page.locator('[role="tablist"]').evaluate((el) => !!el.closest("[inert]")));
    await dialog.getByRole("button", { name: "Share microphone and audio" }).waitFor();
    assert.ok(
      await dialog.locator(".review-totals").evaluate((el) => el.scrollWidth <= el.clientWidth + 1),
      "File counts overlap the toolbar controls",
    );
  };
  const searchPaths = page.getByRole("searchbox", { name: "Filter paths" });
  const source = section("src/cache.ts");
  // Line 10 is context. Its icon defaults to the new side, and both
  // line numbers remain separate targets.
  const note = button("Add note on new line 10 of src/cache.ts");
  const oldNumber = button("Note on old line 10 of src/cache.ts");
  const newNumber = button("Note on new line 10 of src/cache.ts");
  const assertLineTargets = async () => {
    const header = await source.locator(".diff-file-head").boundingBox();
    const pane = await page.locator(".diff-scroll").boundingBox();
    for (const target of [note, oldNumber, newNumber]) {
      const box = await target.boundingBox();
      const left = Math.max(box.x, pane.x);
      const right = Math.min(box.x + box.width, pane.x + pane.width);
      const top = Math.max(box.y, header.y + header.height);
      const bottom = Math.min(box.y + box.height, pane.y + pane.height);
      assert.ok(
        right - left >= 24 && bottom - top >= 24,
        `${target} has ${right - left} × ${bottom - top} pixels visible below the file header`,
      );
    }
  };
  // Offscreen clicks and taps can leave earlier rows behind the sticky
  // header. Tab back to a note and check its actual position before use.
  const focusLineNote = async () => {
    await oldNumber.press("Shift+Tab");
    assert.ok(await note.evaluate((el) => el.matches(":focus-visible")));
    await assertLineTargets();
  };
  const checkLineNote = async () => {
    const dialog = page.getByRole("dialog", { name: "Add review note" });
    await dialog.getByText("src/cache.ts · new side").waitFor();
    assert.equal(await dialog.getByLabel("From line").inputValue(), "10");
    assert.equal(await dialog.getByLabel("to line").inputValue(), "10");
    await page.keyboard.press("Escape");
    await source.locator('[data-old-line="10"] .line-note:focus').waitFor();
  };
  const src = file("src/cache.ts");
  const original = fs.readFileSync(src, "utf8");
  let attempts = 0;
  let busy = false;
  try {
    const cdp = await page.context().newCDPSession(page);
    await cdp.send("Emulation.setTouchEmulationEnabled", { enabled: false });
    await cdp.send("Page.enable");
    // Use an unregistered scheme so this never launches a real desktop application.
    const expectEditor = async (label, suffix = "") => {
      const request = once(cdp, "Page.frameRequestedNavigation", { signal: AbortSignal.timeout(5000) });
      await button(label).click();
      const [{ url }] = await request;
      assert.equal(url, "kamacu-test-ide://file" + encodeURI(process.argv[3]) + suffix);
    };
    // Intercept the new tab before any traffic leaves the test browser.
    const github = "https://github.com/maps/offline";
    const [branch, base] = process.argv.slice(4);
    await page.context().route("https://github.com/**", (route) =>
      route.fulfill({ contentType: "text/html", body: "<title>GitHub fixture</title>" }),
    );
    const expectGitHub = async (link, suffix) => {
      assert.equal(await link.getAttribute("target"), "_blank");
      assert.equal(await link.getAttribute("rel"), "noopener noreferrer");
      const tab = page.context().waitForEvent("page", { timeout: 5000 });
      await link.click();
      const opened = await tab;
      await opened.waitForLoadState();
      assert.equal(opened.url(), github + suffix);
      assert.ok(await opened.evaluate(() => window.opener === null));
      await opened.close();
    };
    const githubLink = (scope) => scope.getByRole("link", { name: "Open on GitHub", exact: true });
    page.on("pageerror", (e) => errors.push(e.message));
    await page.addInitScript(() => sessionStorage.setItem("kamacu:notification-prompt-dismissed", "1"));
    if (axe) await page.addInitScript({ path: axe });
    await page.routeWebSocket("**/api/sessions/*/ws", (socket) => socket.onMessage(() => {}));
    await page.route("**/api/**", async (route) => {
      const url = new URL(route.request().url());
      const name = url.pathname;
      if (busy && name === "/api/sessions" && url.searchParams.has("task_id")) {
        const response = await route.fetch();
        return route.fulfill({
          json: (await response.json()).map((s) => ({ ...s, agentStatus: "working" })),
        });
      }
      if (name.endsWith("/diff/feedback") && ++attempts === 1) return route.abort();
      if (
        /^\/api\/(projects|workspaces|settings|tasks\/\d+)$/.test(name) ||
        name.endsWith("/open-ide") ||
        /\/tasks\/\d+\/diff/.test(name) ||
        (name === "/api/sessions" && url.searchParams.has("task_id"))
      ) {
        return route.continue();
      }
      return route.fulfill({
        json: name === "/api/inbox" ? { items: [], pending_count: 0, has_more: false } : [],
      });
    });
    await page.goto(process.argv[2]);
    await tab("Diff");
    await page.locator(".diff-code-cell").first().waitFor();
    await page.evaluate(() => document.fonts.ready);
    const changedSettings = () =>
      page.evaluate(() => window.dispatchEvent(new StorageEvent("storage", { key: "kamacu:settings-changed" })));
    const setSetting = async (key, value) => {
      const response = await page.request.put(new URL("/api/settings/" + key, page.url()).href, { data: { value } });
      assert.ok(response.ok(), await response.text());
    };
    const launched = page.waitForResponse((response) => response.url().endsWith("/open-ide"));
    await button("Open in IDE").click();
    assert.equal((await launched).status(), 202);
    await setSetting("ide_editor", "none");
    await changedSettings();
    await button("Open src/cache.ts in IDE").waitFor({ state: "detached" });
    await button("Open in IDE").click();
    await page.getByText("No editor configured.").waitFor();
    await expectGitHub(githubLink(review), "/tree/" + branch);
    assert.equal(await section("internal/cache.go").locator('[aria-label="Open internal/cache.go on GitHub"]').getAttribute("aria-disabled"), "true");
    const setup = page.getByRole("link", { name: "Configure editor in Settings" });
    assert.equal(await setup.getAttribute("href"), "/settings?section=workspace#open-in-ide");
    assert.equal(await setup.getAttribute("target"), "_blank");
    // Simulate saving in the Settings tab without losing review state.
    await setSetting("ide_url_template", "kamacu-test-ide://file{file}:{line}");
    await setSetting("ide_editor", "custom");
    await changedSettings();
    await setup.waitFor({ state: "hidden" });
    await expectEditor("Open in IDE");
    assert.equal(await button("Open map.png in IDE").count(), 0);
    await shot("desktop");
    assert.deepEqual(await counts(), ["11", "3", "2", "1", "4", "1"]);
    const embedded = await review.boundingBox();
    const tree = page.getByRole("navigation", { name: "Changed files" });
    await tree.getByTitle("internal/cache.go").click();
    await tree.locator('[title="internal/cache.go"][aria-current="true"]').waitFor();
    await fullscreen.press("Enter");
    await assertFullscreen();
    assert.ok(
      await section("internal/cache.go").evaluate((el) => Math.abs(el.offsetTop - el.parentElement.scrollTop) <= 1),
      "Fullscreen lost the current file",
    );
    await shot("fullscreen");
    await group("Markdown").click();
    await button("Read offline.md as a document").click();
    await page.getByRole("dialog").getByText("Read your saved maps offline.").waitFor();
    await page.keyboard.press("Escape");
    await exitFullscreen.waitFor();
    await button("Find in patch").click();
    await page.getByRole("textbox", { name: "Find in patch" }).press("Escape");
    await button("Close search").waitFor({ state: "hidden" });
    await exitFullscreen.waitFor();
    await page.locator(".review-toolbar").click({ position: { x: 1, y: 1 } });
    // Radix consumes Escape until the document trigger's tooltip finishes closing.
    await page.locator('[role="tooltip"]').waitFor({ state: "detached" });
    await page.keyboard.press("Escape");
    await fullscreen.waitFor();
    assert.deepEqual(await review.boundingBox(), embedded);
    assert.ok(await page.locator('[role="tablist"]').evaluate((el) => !el.closest("[inert]")));
    assert.deepEqual(await paths(), ["docs/offline.md"]);
    await group("Config").click();
    assert.equal((await paths()).length, 4);
    await searchPaths.fill("android");
    assert.deepEqual(await paths(), ["config/android.xml"]);
    await searchPaths.fill("not-in-this-patch");
    await button("Show all 11 files").click();
    await group("Others").click();
    assert.deepEqual(await paths(), ["map.png"]);
    await button("Show all files — 1 of 11 files").waitFor();
    await shot("others");
    await button("Add file note on map.png").click();
    await page.getByRole("textbox", { name: "Review note" }).fill("Check this image.");
    await button("Save draft").click();
    await button("Review draft notes for map.png — 1").waitFor();
    await button("Edit draft").click();
    await page.getByRole("textbox", { name: "Review note" }).fill("Verify the image.");
    await button("Save changes").click();
    await page.getByText("Verify the image.").waitFor();
    await button("Remove draft").click();
    await group("Code").click();
    await button("Customize filters").click();
    await button("Only").click();
    await button(".go").click();
    assert.deepEqual(await paths(), ["internal/cache.go"]);
    await button(".go").click();
    await page.getByLabel("Extension to classify").selectOption(".xml");
    const fileType = page.getByLabel("File type for this extension");
    await fileType.selectOption({ label: "Others" });
    assert.deepEqual(await counts(), ["11", "3", "2", "1", "3", "2"]);
    await fileType.selectOption("code");
    assert.deepEqual(await counts(), ["11", "4", "2", "1", "3", "1"]);
    await shot("customize");
    await page.getByLabel("Add extensions separated by commas").fill(".test.ts, GO");
    await button("Add").click();
    assert.deepEqual(await counts(), ["3", "1", "2", "0", "0", "0"]);
    await button("Done").click();
    await button("Customize 2 active filters").waitFor();
    await button(".xml → Code — Restore default type").waitFor();
    await button("Reset").click();
    assert.equal(await section("src/generated.ts").locator(".diff-code-cell").count(), 0);
    await button("Find in patch").click();
    const search = page.getByRole("textbox", { name: "Find in patch" });
    await search.fill("lastTile");
    const generated = section("src/generated.ts");
    await generated.locator("[data-current-match]").waitFor();
    assert.equal(await generated.locator(".diff-code-row").count(), 400);
    await generated.locator('[data-new-line="10001"]').waitFor();
    assert.equal(await generated.getByRole("checkbox").isChecked(), false);
    await shot("search");
    await group("Tests").click();
    await page.getByText("No matches", { exact: true }).waitFor();
    await button("Close search").click();
    await group("Code").click();
    await page.getByRole("checkbox", { name: "Mark cache.go as viewed" }).click();
    await page
      .getByRole("checkbox", { name: "Mark cache.go as not viewed", checked: true })
      .waitFor();
    await page.getByRole("checkbox", { name: "Unviewed" }).check();
    assert.deepEqual(await paths(), ["src/cache.ts", "src/generated.ts"]);
    await button("Next unviewed file — 1/11 viewed").waitFor();
    await page.getByRole("checkbox", { name: "Unviewed" }).uncheck();
    const refreshed = page.waitForResponse(
      (response) => response.url().endsWith("/diff") && response.ok(),
    );
    await page.getByRole("checkbox", { name: "Mark cache.go as not viewed" }).click();
    await refreshed;
    await page.getByRole("checkbox", { name: "Mark cache.go as viewed", checked: false }).waitFor();
    fs.writeFileSync(src, original.replace("true", "temporarilyChanged"));
    await source.getByRole("button", { name: /earlier line/ }).click();
    await source
      .getByRole("alert")
      .filter({ hasText: /changed since/ })
      .waitFor();
    await source.locator('[data-new-line="13"]').waitFor();
    fs.writeFileSync(src, original);
    await button("Retry").click();
    await source.locator('[data-new-line="1"]').waitFor();
    await source.getByRole("button", { name: /lines below/ }).click();
    await source.locator('[data-new-line="21"]').waitFor();
    assert.deepEqual(await source.locator(".word-edit").allTextContents(), ["false", "true"]);
    await focusLineNote();
    await page.keyboard.press("Enter");
    await checkLineNote();
    // Show the expanded context from the start of this file.
    await tree.getByTitle("src/cache.ts").click();
    await assertLineTargets();
    await shot("context");
    await source.locator(".file-collapse").click();
    await expectEditor("Open src/cache.ts in IDE", "/src/cache.ts:13");
    await expectGitHub(source.getByRole("link", { name: "Open src/cache.ts on GitHub" }), "/blob/" + branch + "/src/cache.ts#L13");
    await source.locator(".file-collapse").click();
    await button("Open full file cache.ts").click();
    await page.locator(".full-source-row.target").waitFor();
    await button("Old").click();
    await page.getByRole("spinbutton", { name: "Go to line" }).fill("13");
    await button("Go").click();
    await page.locator(".full-source-row.target").filter({ hasText: "false" }).waitFor();
    assert.equal(await button(/Open line .* in IDE/).count(), 0);
    await expectGitHub(githubLink(page.getByRole("dialog")), "/blob/" + base + "/src/cache.ts#L13");
    await button("New").click();
    await expectEditor("Open line 13 in IDE", "/src/cache.ts:13");
    await expectGitHub(githubLink(page.getByRole("dialog")), "/blob/" + branch + "/src/cache.ts#L13");
    await shot("full-file");
    await button("Back to diff").click();
    await page.waitForFunction(
      () => document.activeElement?.closest(".diff-review") != null,
      null,
      { timeout: 1500 },
    );
    await button("Split view").click();
    await shot("split");
    await button("Note on old line 13 of src/cache.ts").click();
    await button("Ask a question").click();
    await page.getByLabel("From line").fill("11");
    await expectGitHub(githubLink(page.getByRole("dialog")), "/blob/" + base + "/src/cache.ts#L11-L13");
    await page.getByRole("textbox", { name: "Review note" }).fill("Why did this flag change?");
    await shot("note");
    await button("Save draft").click();
    await tab("Agent");
    await tab("Diff");
    await button(/Review 1 draft/).waitFor();
    assert.equal((await paths()).length, 3);
    await group("Tests").click();
    await button("Note on new line 2 of src/cache.test.ts").click();
    await button("Request a change").click();
    await page.getByRole("textbox", { name: "Review note" }).fill("Cover the uncached case.");
    await button("Save draft").click();
    fs.writeFileSync(src, fs.readFileSync(src, "utf8").replace("true", "useCache"));
    await button("Review 2 drafts").click();
    await button("Reattach").waitFor();
    assert.ok(await button("Send to agent").isDisabled());
    await shot("outdated");
    await button("Reattach").click();
    await button("Note on new line 13 of src/cache.ts").click();
    await button("Reattach note").click();
    await group("Code").click();
    await button(/Review 2 draft/).click();
    await page.getByRole("dialog").getByRole("button", { name: "Edit" }).last().click();
    await page.getByRole("textbox", { name: "Review note" }).fill("Cover the uncached case, too.");
    await button("Save changes").click();
    const preview = page.locator("pre.select-text");
    assert.match(await preview.textContent(), /Question · src\/cache.ts · new line 13/);
    assert.match(await preview.textContent(), /useCache/);
    assert.match(await preview.textContent(), /uncached case, too/);
    await shot("preview");
    await button("Send to agent").click();
    await page.getByText(/Delivery could not be confirmed/).waitFor();
    assert.equal(attempts, 1);
    await button("Send to agent").click();
    await page.getByText(/Submitted 2 notes/).waitFor();
    assert.equal(attempts, 2);
    await button("Dismiss").click();
    fs.writeFileSync(src, fs.readFileSync(src, "utf8").replace("useCache", "options.offline"));
    fs.writeFileSync(file("config/tiles.yaml"), "cache: false\n");
    fs.unlinkSync(file(".github/workflows/checks.yml"));
    fs.writeFileSync(file("src/map.ts"), "export const version = 2;\n");
    await button("Refresh diff").click();
    await button(/Last feedback · 3 updated · 1 left/).waitFor();
    await page.getByText("1 updated file hidden").waitFor();
    await page.getByRole("checkbox", { name: "Updated since feedback" }).check();
    assert.deepEqual(await paths(), ["src/cache.ts", "src/map.ts"]);
    await source.getByText("Why did this flag change?").waitFor();
    await shot("updated");
    await button(/Last feedback · 3 updated/).click();
    await page.getByRole("dialog").getByText(".github/workflows/checks.yml").waitFor();
    await page.keyboard.press("Escape");
    await button("Show all files").click();
    assert.equal((await paths()).length, 11);
    // Reserve room for two-digit counts on every filter during the width checks.
    await page.addStyleTag({ content: ".diff-types button span { min-width: 2ch; }" });
    for (const width of [1440, 1220, 1140, 1010, 900, 810, 768, 650, 545, 430]) {
      await page.setViewportSize({ width, height: 840 });
      await page.evaluate(
        () =>
          new Promise((resolve) =>
            requestAnimationFrame(() => requestAnimationFrame(() => resolve())),
          ),
      );
      for (const selector of [".diff-tools", ".diff-types", ".diff-scroll"]) {
        assert.ok(
          await page.locator(selector).evaluate((el) => el.scrollWidth <= el.clientWidth + 1),
          selector + " overflows at " + width,
        );
      }
    }
    busy = true;
    await page.reload();
    await tab("Diff");
    await button(/Last feedback · 3 updated/).waitFor();
    await cdp.send("Emulation.setTouchEmulationEnabled", { enabled: true });
    await page.setViewportSize({ width: 390, height: 844 });
    await button("Browse files").waitFor();
    await button("Browse files").tap();
    await searchPaths.fill("src/cache.ts");
    await page.getByRole("navigation", { name: "Changed files" }).getByTitle("src/cache.ts").tap();
    await button("Show all files").tap();
    await group("Code").click();
    await page.locator(".diff-tree-panel").waitFor({ state: "detached" });
    await page.locator(".diff-scroll").evaluate((el) => (el.scrollTop = 0));
    await shot("mobile");
    assert.equal(
      await source
        .locator(".line-note")
        .first()
        .evaluate((el) => getComputedStyle(el).opacity),
      "1",
    );
    await button("Add note on new line 13 of src/cache.ts").tap();
    await page.getByRole("textbox", { name: "Review note" }).fill("Copy while busy.");
    await button("Save draft").tap();
    await button(/Review 1 draft/).tap();
    await page.getByText(/agent is busy/).waitFor();
    assert.ok(await button("Send to agent").isDisabled());
    await page.context().grantPermissions(["clipboard-read", "clipboard-write"]);
    await button("Copy").tap();
    await page.getByText("Copied", { exact: true }).waitFor();
    assert.equal(
      await page.evaluate(() => navigator.clipboard.readText()),
      await preview.textContent(),
    );
    await shot("mobile-copy");
    await page.keyboard.press("Escape");
    const sameRow = async (left, right) => {
      const a = await left.boundingBox();
      const b = await right.boundingBox();
      assert.ok(Math.abs((a.y + a.height / 2) - (b.y + b.height / 2)) <= 1, "Narrow actions wrapped");
    };
    await sameRow(source.locator(".diff-counts"), source.locator(".file-viewed"));
    await focusLineNote();
    await button("Customize filters").click();
    await shot("mobile-menu");
    await button("Done").click();
    await page.setViewportSize({ width: 320, height: 720 });
    await assertLineTargets();
    await shot("narrow");
    await note.tap();
    await checkLineNote();
    await sameRow(button("Browse files"), fullscreen);
    await sameRow(source.locator(".diff-counts"), source.locator(".file-viewed"));
    await fullscreen.tap();
    await assertFullscreen();
    await button(/Review 1 draft/).waitFor();
    await assertLineTargets();
    await shot("narrow-fullscreen");
    await sameRow(button("Browse files"), exitFullscreen);
    await exitFullscreen.tap();
    await fullscreen.waitFor();
    await button(/Review 1 draft/).waitFor();
    for (const selector of [".diff-tools", ".diff-types", ".diff-scroll"]) {
      assert.ok(
        await page.locator(selector).evaluate((el) => el.scrollWidth <= el.clientWidth + 1),
        selector + " overflows",
      );
    }
    assert.deepEqual(errors, []);
    assert.deepEqual(issues, [], JSON.stringify(issues));
  } catch (e) {
    await shot("failure");
    console.error(errors, (await page.locator("body").innerText()).slice(0, 600));
    throw e;
  } finally {
    await browser.close();
  }
})();
