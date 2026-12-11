// Run against a Vite preview. Fixture requests never reach a live Kamacu board.
const { chromium } = require(
  process.env.KAMACU_PLAYWRIGHT_PACKAGE || "playwright",
);
const assert = require("node:assert/strict");

(async () => {
  const browser = await chromium.launch({
    executablePath: process.env.KAMACU_BROWSER_EXECUTABLE,
    args: ["--no-sandbox"],
  });
  try {
    const page = await browser.newPage({
      viewport: { width: 1440, height: 900 },
    });
    page.setDefaultTimeout(10000);
    const errors = [];
    const writes = [];
    page.on("pageerror", (e) => errors.push(e.message));
    const board = {
      id: 1,
      name: "Payments",
      github_repo: "acme/payments",
      automation_board_key: "payments-board",
      workspace_id: 1,
      icon_letters: "PA",
      icon_color: "#888888",
    };
    const q = {
      id: "review",
      task_id: 1,
      project_id: 1,
      automation_project_id: 1,
      task_title: "Retry payments",
      project_name: "Payments",
      session_id: "one",
      question: "Send the reviewer feedback?",
      abstract: "",
      context: "",
      summary: "Review feedback",
      options: [],
      origin: "observer",
      kind: "question",
      delivery_mode: "text",
      status: "pending",
      revision: 1,
      created_at: 1,
      updated_at: 1,
    };
    const raw = {
      id: 4,
      created_at: 1,
      status: "pending",
      source_name: "GitHub",
      event: {
        repository: "acme/payments",
        reason: "review_requested",
        title: "Retry limit",
        subject_type: "PullRequest",
      },
    };
    let config = {
      profile_id: 1,
      revision: 1,
      rules: [],
      context_bytes: 1500000,
      output_tokens: 4000,
      timeout_seconds: 300,
    };
    let triage = { id: "triage", revision: 1, status: "active", rules: [] };
    await page.route("**/api/**", async (route) => {
      const request = route.request();
      const path = new URL(request.url()).pathname;
      let data = [];
      if (request.method() !== "GET") writes.push(path);
      if (path === "/api/projects")
        data = [
          board,
          {
            ...board,
            id: 2,
            name: "Web",
            github_repo: "acme/web",
            automation_board_key: "web-board",
          },
        ];
      if (path === "/api/workspaces") data = [{ id: 1, name: "Team" }];
      if (path === "/api/monitor") data = { profiles: [], workspaces: [] };
      if (path === "/api/settings")
        data = { notification_auto_process: { value: "off" } };
      if (path === "/api/automations/activity")
        data = { items: [], has_more: false };
      if (path === "/api/inbox")
        data = { items: [q], pending_count: 1, has_more: false };
      if (path === "/api/inbox/review") data = q;
      if (path === "/api/notifications")
        data = { items: [raw], pending_count: 1, has_more: false };
      if (path === "/api/notifications/status")
        data = { pending_count: 1, processing: null, model_configured: true };
      if (path === "/api/inbox-agent/config") {
        if (
          request.method() === "PUT" &&
          request.postDataJSON().revision !== config.revision
        )
          return route.fulfill({
            status: 409,
            json: { error: "Inbox settings changed" },
          });
        if (request.method() === "PUT")
          config = {
            ...request.postDataJSON(),
            revision: config.revision + 1,
            rules: request
              .postDataJSON()
              .rules.map((r, i) => ({ ...r, id: r.id || "rule-" + i })),
          };
        data = config;
      }
      if (path === "/api/notifications/rules") {
        if (request.method() === "PUT") {
          const body = request.postDataJSON();
          assert.equal(body.future_only, true);
          triage = {
            ...triage,
            revision: triage.revision + 1,
            rules: body.rules,
          };
        }
        data = request.method() === "GET" ? [triage] : triage;
      }
      if (path === "/api/inbox-agent/preview")
        data = {
          message: q.question,
          decision: {
            outcome: "reply",
            answer: "Send it",
            reason: "The reviewer requested a new test.",
          },
        };
      await route.fulfill({ json: data });
    });
    const base = process.argv[2];
    await page.goto(base + "/inbox?message=review");
    const main = page.getByRole("main").last();
    const answer = main.getByLabel("Write your own answer");
    await answer.fill("Send it");
    await main.getByRole("button", { name: "More rule actions" }).click();
    await page.getByRole("menuitem", { name: "Create reply rule…" }).click();
    let dialog = page.getByRole("dialog", { name: "Create reply rule" });
    assert.equal(await dialog.getByLabel("Applies to").inputValue(), "1");
    assert.match(
      await dialog.getByLabel("Instruction").inputValue(),
      /Send it/,
    );
    await dialog
      .getByLabel("Instruction")
      .fill(
        "When the reviewer requests tests, send the feedback to the existing task.",
      );
    await dialog.getByRole("button", { name: "Preview example" }).click();
    await dialog.getByText(/Would reply: Send it/).waitFor();
    await dialog.getByRole("button", { name: "Save rule" }).click();
    await dialog.waitFor({ state: "hidden" });
    assert.equal(await answer.inputValue(), "Send it");
    assert.equal(config.rules[0].project_id, 1);
    assert.equal(config.rules[0].board_key, board.automation_board_key);
    await page.goto(base + "/notifications");
    await page
      .getByRole("article")
      .filter({ hasText: "Retry limit" })
      .getByRole("button", { name: "More rule actions" })
      .click();
    await page.getByRole("menuitem", { name: "Create triage rule…" }).click();
    dialog = page.getByRole("dialog", { name: "Create triage rule" });
    assert.equal(await dialog.getByLabel("Applies to").inputValue(), "1");
    await dialog
      .getByLabel("Instruction")
      .fill("Group related review comments.");
    await dialog.getByRole("button", { name: "Save rule" }).click();
    await dialog.waitFor({ state: "hidden" });
    assert.equal(triage.rules[0].project_id, 1);
    await page.goto(base + "/automations?view=reply");
    await page.getByRole("button", { name: "Add rule" }).click();
    dialog = page.getByRole("dialog", { name: "Create reply rule" });
    assert.equal(await dialog.getByLabel("Applies to").inputValue(), "");
    assert.equal(
      await dialog.getByRole("button", { name: "Save rule" }).isDisabled(),
      true,
    );
    await dialog.getByLabel("Applies to").selectOption("0");
    const manual = "When asked about the test environment, reply staging.";
    await dialog.getByLabel("Instruction").fill(manual);
    await dialog.getByRole("button", { name: "Save rule" }).click();
    await dialog.waitFor({ state: "hidden" });
    assert.equal(config.rules[1].project_id, 0);
    const row = page.getByRole("listitem").filter({ hasText: manual });
    await row.getByRole("button", { name: "Edit" }).click();
    dialog = page.getByRole("dialog", { name: "Edit reply rule" });
    await dialog.getByLabel("Enable rule").uncheck();
    // Another settings client commits while the dialog is open.
    config = {
      ...config,
      revision: config.revision + 1,
      snooze_review_paused: true,
    };
    await dialog.getByRole("button", { name: "Save rule" }).click();
    await dialog
      .getByRole("button", { name: "Keep draft with latest settings" })
      .click();
    assert.equal(await dialog.getByLabel("Enable rule").isChecked(), false);
    await dialog.getByRole("button", { name: "Save rule" }).click();
    await dialog.waitFor({ state: "hidden" });
    assert.equal(config.snooze_review_paused, true);
    assert.equal(config.rules[1].enabled, false);
    assert.equal(config.rules[0].enabled, true);
    assert.deepEqual(
      writes.filter((p) => p.endsWith("/answer") || p.endsWith("/process")),
      [],
    );
    await page.goto(base + "/automations?board=2&view=reply");
    const sidebarLink = page
      .getByRole("link", { name: "Handle inbox messages", exact: true })
      .first();
    // A collapsed sidebar shows the Automations icon in place of its controls.
    if (!(await sidebarLink.isVisible())) {
      const expand = page.getByRole("button", { name: /expand inbox/i });
      await expand.click();
    }
    assert.equal(
      await sidebarLink.getAttribute("href"),
      "/automations?board=2&view=reply",
    );
    await page
      .getByRole("region", { name: "Automations", exact: true })
      .getByText("Off", { exact: true })
      .waitFor();
    assert.deepEqual(errors, []);
    console.log(
      "Contextual reply, preview, draft preservation, triage, and manual rule flows passed.",
    );
  } finally {
    await browser.close();
  }
})().catch((err) => {
  console.error(err);
  process.exitCode = 1;
});
