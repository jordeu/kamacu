// KAMACU_BROWSER_TEST=1 go test ./internal/api -run '^TestDynamicContextBrowser$'
const { chromium } = require(process.env.KAMACU_PLAYWRIGHT_PACKAGE || "playwright");
const assert = require("node:assert/strict");

(async () => {
  const [base, id] = process.argv.slice(2);
  const browser = await chromium.launch({
    executablePath: process.env.KAMACU_BROWSER_EXECUTABLE,
    args: ["--no-sandbox"],
  });
  const page = await browser.newPage({ viewport: { width: 1360, height: 980 } });
  page.setDefaultTimeout(7500);
  const errors = [];
  const submissions = [];
  const shots = process.env.KAMACU_CONTEXT_SCREENSHOTS;
  const shot = async (name) => {
    if (shots) await page.screenshot({ animations: "disabled", path: `${shots}/${name}.png` });
  };
  page.on("pageerror", (error) => errors.push(error.message));
  page.on("console", (msg) => {
    if (msg.type() === "error") console.error(msg.text());
  });
  const by = (role, name) => page.getByRole(role, { name, exact: true });
  const button = (name) => by("button", name);
  try {
    let stale = false;
    await page.route("**/api/**", (route) => {
      const req = route.request();
      const path = new URL(req.url()).pathname;
      if (path === `/api/projects/${id}/tasks` && req.method() === "POST") {
        submissions.push(req.postDataJSON());
        if (stale) {
          stale = false;
          return route.fulfill({ status: 409, json: { code: "context_changed", error: "Refresh context" } });
        }
      }
      if (/^\/api\/(projects|workspaces|tasks|context|agents)(\/|$)/.test(path)) return route.continue();
      if (path === "/api/settings") return route.continue();
      if (path === "/api/notifications/rules") return route.fulfill({ json: [{ rules: [], revision: 1 }] });
      if (path === "/api/inbox-agent/config") return route.fulfill({ json: { rules: [], revision: 1 } });
      if (req.resourceType() === "eventsource") return route.fulfill({ status: 204 });
      if (path === "/api/worktrees")
        return route.fulfill({ json: { counts: { total: 0, orphaned: 0 }, projects: [], unregistered: [] } });
      if (path === "/api/monitor")
        return route.fulfill({ json: { profiles: [], workspaces: [], default_profile_id: 1 } });
      return route.fulfill({ json: [] });
    });
    const settings = `${base}/settings?section=context&scope=project&owner_id=${id}`;
    await page.goto(settings);
    const enabled = page.getByRole("switch", { name: /Dynamic selection/ });
    await enabled.waitFor();
    assert.equal(await enabled.isChecked(), false);
    await button("Compare instructions").click();
    const compared = page.getByRole("dialog").locator("pre");
    await compared.waitFor();
    assert.match(await compared.innerText(), /My custom workflow/);
    assert.match(await compared.innerText(), /dynamic_context/);
    await page.keyboard.press("Escape");
    await enabled.click();
    assert.ok(await by("checkbox", "Always include new-task").isDisabled());
    await by("checkbox", "Always include Database").click();
    await page.getByText("Saved rules in other projects (1)").waitFor();
    await page.getByText("Legacy · Dynamic").waitFor();
    await shot("rules");
    await button("Edit Global").first().click();
    await page.getByRole("heading", { name: "Global rules" }).waitFor();
    assert.equal(await by("checkbox", "Always include Database").isChecked(), false);
    await page.getByText("Unsaved changes in", { exact: false }).first().locator("button").click();
    await enabled.waitFor();
    assert.ok(await enabled.isChecked());
    assert.ok(await by("checkbox", "Always include Database").isChecked());
    await button("Review changes").click();
    await page.getByText(/1 project affected · 1 unchanged/).waitFor();
    await page.getByText("Now optional · Build tools").waitFor();
    await shot("impact");
    const api = `${base}/api/projects/${id}/context?view=dynamic`;
    assert.equal((await (await page.request.get(api)).json()).mode, "legacy");
    await button("Save changes").click();
    await page.getByText("Changes saved").waitFor();
    const discovery = await (await page.request.get(api)).json();
    assert.equal(discovery.mode, "dynamic");
    assert.equal(discovery.items.length, 1);
    assert.equal(discovery.items[0].name, "build");
    await page.setViewportSize({ width: 390, height: 844 });
    await by("checkbox", "Always include Database").evaluate((el) => el.scrollIntoView({ block: "center" }));
    await shot("rules-mobile");
    assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth));
    await page.goto(`${base}/projects/${id}`);
    await page.getByRole("button", { name: /^New task/ }).click();
    await page.locator("#task-title").fill("Diagnose build");
    await page.getByText("Additional context", { exact: false }).first().click();
    assert.equal(await by("checkbox", "Select Database").count(), 0);
    await by("searchbox", "Filter additional context").fill("release");
    await by("checkbox", "Select Build tools").click();
    await shot("new-task-mobile");
    stale = true;
    await button("Create task").click();
    await button("Refresh context").click();
    assert.equal(await page.locator("#task-title").inputValue(), "Diagnose build");
    await page.getByText("Additional context", { exact: false }).first().click();
    await by("checkbox", "Select Build tools").click();
    const created = page.waitForResponse(
      (r) => r.url().endsWith(`/projects/${id}/tasks`) && r.request().method() === "POST",
    );
    await button("Create task").click();
    const task = await (await created).json();
    assert.deepEqual(submissions[1].dynamic_context, [discovery.items[0].id]);
    assert.equal(submissions[1].context_revision, discovery.revision);
    assert.equal(task.context_summary.selected_count, 1);
    await page.getByRole("dialog").waitFor({ state: "hidden" });
    await page.getByRole("button", { name: /^New task/ }).click();
    await page.locator("#task-title").fill("No optional context");
    await button("Create task").click();
    await page.getByRole("dialog").waitFor({ state: "hidden" });
    assert.deepEqual(submissions[2].dynamic_context, []);
    const taskURL = `${base}/api/tasks/${task.id}`;
    assert.ok((await page.request.patch(taskURL, { data: { recurrent: true } })).ok());
    await page.setViewportSize({ width: 1280, height: 900 });
    await page.goto(`${base}/projects/${id}/tasks/${task.id}`);
    await by("tab", "Context").click();
    await page.getByText("Selected at creation · 1").waitFor();
    await button("Review future context").click();
    const choice = by("checkbox", "Select Build tools");
    await choice.waitFor();
    assert.ok(await choice.isChecked());
    await choice.click();
    await shot("future-runs");
    await button("Save future context").click();
    await button("Review future context").waitFor();
    const saved = await (await page.request.get(taskURL + "/context")).json();
    assert.deepEqual(saved.next_dynamic_context, []);
    assert.equal(saved.entries.filter((e) => e.inclusion === "dynamic").length, 1);
    // A competing edit should cause a conflict. Refresh both revisions.
    await button("Review future context").click();
    await choice.click();
    const updated = await page.request.put(taskURL + "/context/recurrence", {
      data: {
        expected_template_revision: saved.template_revision,
        context_revision: discovery.revision,
        dynamic_context: [discovery.items[0].id],
      },
    });
    assert.ok(updated.ok());
    await button("Save future context").click();
    await button("Refresh rules and choices").click();
    await page.getByText("Current Always rules plus 1 saved addition").waitFor();
    assert.ok(await button("Save future context").isDisabled());

    // A promoted addition stays required even if we drop it from the template.
    const policyURL = `${base}/api/context/policy`;
    const policy = await (await page.request.get(`${policyURL}?scope=project&owner_id=${id}`)).json();
    const edit = {
      scope: "project",
      owner_id: Number(id),
      expected_revision: policy.revision,
      changes: [{ source_id: discovery.items[0].id, action: "require" }],
    };
    const preview = await (await page.request.post(policyURL + "/preview", { data: edit })).json();
    assert.ok(preview.preview_id);
    assert.ok(
      (await page.request.put(policyURL, { data: { ...edit, preview_id: preview.preview_id } })).ok(),
    );
    await page.reload();
    await by("tab", "Context").click();
    await button("Review future context").click();
    const keep = by("checkbox", "Keep Build tools (project)");
    await keep.waitFor();
    assert.ok(await keep.isChecked());
    await keep.click();
    await page.getByText("Only while required · Build tools (project)").waitFor();
    await button("Save future context").click();
    await button("Review future context").waitFor();
    const future = await (await page.request.get(taskURL + "/context")).json();
    assert.deepEqual(future.next_dynamic_context, []);
    assert.deepEqual(future.entries, saved.entries);

    // A project with only mandatory sources should offer no empty picker.
    await page.goto(`${base}/projects/${id}`);
    await page.getByRole("button", { name: /^New task/ }).click();
    await page.locator("#task-title").fill("Always only");
    await page.getByText("Always included · 4 skills · 1 memory").waitFor();
    assert.equal(await page.getByText("Additional context", { exact: false }).count(), 0);
    const automatic = page.waitForResponse(
      (r) => r.url().endsWith(`/projects/${id}/tasks`) && r.request().method() === "POST",
    );
    await button("Create task").click();
    assert.equal((await (await automatic).json()).context_summary.reason, "no_candidates");
    assert.deepEqual(submissions[3].dynamic_context, []);
    assert.equal(submissions[3].context_revision, preview.policy.revision);
    assert.deepEqual(errors, []);
  } catch (error) {
    await shot("failure");
    console.error(errors, (await page.locator("body").innerText()).slice(-1800));
    throw error;
  } finally {
    await browser.close();
  }
})().catch((error) => {
  console.error(error);
  process.exitCode = 1;
});
