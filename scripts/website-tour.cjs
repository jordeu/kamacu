// Additional fictional states for the public site. Unhandled requests fall
// through to the documentation tour's isolated API and terminal fixtures.
module.exports = async function websiteTour({ page, base, shot, projects, tasks, question, ago }) {
  const atlas = projects[0];
  atlas.github_repo = "example/atlas";
  const audit = "Audit trail data";
  const today = new Date(ago(0)).toLocaleDateString("en-US", {
    month: "short",
    day: "numeric",
    timeZone: "UTC",
  });
  Object.assign(tasks[1], { id: 115, title: audit, agent_id: 1, recurrent: true });
  Object.assign(tasks[2], { snoozed_until: ago(-180), snoozed_from: "in_review" });
  Object.assign(tasks[8], { title: audit + " - " + today, recurrent: true });
  const prs = ["Simplify trail markers", "Add trail surface filters"].map((title, i) => ({
    number: 89 - i,
    title,
    author: ["alex", "mira"][i],
    checks: i ? "pending" : "pass",
    updatedAt: ago(8 + i * 18),
    url: "https://github.com/example/atlas/pull/" + (89 - i),
  }));

  const review = {
    ...prs[0],
    state: "OPEN",
    headRefName: "map/simpler-markers",
    baseRefName: "main",
    commits: 3,
    body: "## Simplify trail markers\n\nReplace overlapping pins with a single marker for each trailhead.\n\n### Review checklist\n\n- Check that nearby trails stay distinguishable at low zoom.\n- Confirm that selecting a marker opens the right trail.\n- Run the marker tests with the offline map cache enabled.",
  };
  const reviewTask = {
    ...tasks[3],
    id: 116,
    source: "github_pr",
    pr_number: review.number,
    title: review.title,
    pr_base_ref: "main",
    branch: review.headRefName,
    worktree_path: "/home/sam/.kamacu/worktrees/atlas/review-89",
  };
  const feedback = {
    ...question,
    id: "gpx",
    origin: "notification",
    source_name: "GitHub · Atlas Maps",
    source_url: tasks[6].pr_links[0].url,
    task_id: 107,
    task_title: tasks[6].title,
    session_id: "",
    summary: "Keep elevation data and test missing timestamps.",
    context: "Keep elevation in the exported file and add a test for routes with missing timestamps.",
    question: "Send both review comments to the GPX export agent?",
    linked_tasks: [
      { task_id: 107, project_id: 1, title: tasks[6].title, status: "in_review", role: "implementation" },
    ],
    options: [
      { id: "send", label: "Send both comments" },
      { id: "later", label: "Leave for later" },
    ],
  };
  const completion = {
    ...question,
    id: "ready",
    kind: "completion",
    task_id: 104,
    question: "Offline maps are ready for review. What’s next?",
    summary: "Saved trails now open in airplane mode.",
    context:
      "Codex cached the route, limited map downloads to Wi-Fi and ran all 12 offline tests. They passed.",
    options: [{ id: "move_to_review", recommended: true }, { id: "move_to_done" }, { id: "exit" }],
  };
  const rule = {
    id: "offline-tests",
    project_id: 1,
    enabled: true,
    text: "For Atlas Maps, if the agent asks which tests to run after a cache change, reply “Run the offline suite first.”",
  };
  const answered = {
    ...question,
    id: "tests",
    question: "Which tests should I run after changing the route cache?",
    summary: "The route cache is ready to test.",
    context: "The offline suite covers cache changes.",
    status: "answered",
    answer_source: "inbox_agent",
    delivery_status: "sent",
    options: [],
    answer: "Run the offline suite first.",
    automation: {
      status: "answered",
      config_revision: 3,
      rules: [rule],
      answer: "Run the offline suite first.",
      reason: "The Atlas Maps agent asked about test order after changing the route cache.",
    },
  };
  const messages = [{ ...question, summary: "Map tiles add 40 MB per trip." }, feedback];
  const responses = {
    assistant: { agent: { id: 2, name: "Codex", engine: "codex" }, prompts: { 2: "/voice" } },
    "tasks/104/isolation": { enabled: false },
    "inbox/catch-up": messages,
    "inbox/offline/history": { items: [], has_more: false },
    "projects/1/pull-requests": { state: "ok", stale: false, fetchedAt: ago(1), prs, reviewed: [] },
    "projects/1/pull-requests/89/review": { task: reviewTask, pr: review },
    "projects/1/pull-requests/89": review,
    "tasks/116": reviewTask,
    "inbox-agent/config": {
      profile_id: 1,
      revision: 3,
      rules: [rule],
      context_bytes: 1500000,
      output_tokens: 4000,
      timeout_seconds: 300,
    },
    "inbox/tests": answered,
    "inbox/ready": completion,
    "notifications/status": { pending_count: 0, processing: null, model_configured: true },
    "notifications/rules": [
      {
        id: "rules",
        revision: 1,
        status: "active",
        rules: [
          {
            id: "review",
            project_id: 1,
            enabled: true,
            revision: 1,
            text: "Group new review comments by pull request. Link the matching task and ask whether to send the feedback to its agent.",
          },
          {
            id: "ci",
            project_id: 1,
            enabled: true,
            revision: 1,
            text: "Skip successful CI runs. For failed checks on my pull requests, name the failed job and link the logs.",
          },
        ],
      },
    ],
  };
  await page.route("**/api/**", (route) => {
    const url = new URL(route.request().url());
    const key = url.pathname.slice(5);
    if (key === "inbox") {
      const items = url.searchParams.get("view") === "archived" ? [answered] : messages;
      return route.fulfill({ json: { items, pending_count: messages.length, has_more: false } });
    }
    if (key === "sessions" && url.searchParams.get("task_id") === "104") {
      const session = { taskId: 104, status: "running", createdAt: ago(15) };
      return route.fulfill({
        json: [
          { ...session, id: "session-104", kind: "agent", engine: "codex", label: "Agent" },
          { ...session, id: "tests-104", kind: "bash", label: "Bash 1" },
          { ...session, id: "server-104", kind: "bash", label: "Dev server" },
        ],
      });
    }
    if (responses[key]) return route.fulfill({ json: responses[key] });
    return route.fallback();
  });
  await page.routeWebSocket("**/api/sessions/{tests,server}-104/ws", (socket) => {
    const shell = socket.url().includes("tests-104")
      ? [
          "$ git status --short",
          " M src/trails.ts",
          " M src/trails.test.ts",
          "",
          "$ npm test -- trails",
          "",
          "  \x1b[32mPASS\x1b[0m  src/trails.test.ts",
          "",
          "    \x1b[32m✓\x1b[0m opens a saved trail offline",
          "    \x1b[32m✓\x1b[0m falls back to the network for new trails",
          "    \x1b[32m✓\x1b[0m keeps cached routes after restart",
          "",
          "  Tests:  \x1b[32m12 passed\x1b[0m",
          "  Time:   0.81 s",
          "",
          "$ ",
        ]
      : ["$ npm run dev", "Atlas Maps development server ready."];
    socket.send(Buffer.from("0" + shell.join("\r\n")));
  });

  const button = (name) => page.getByRole("button", { name, exact: true });
  const tab = (name) => page.getByRole("tab", { name, exact: true }).click();
  const open = async (route, width, height) => {
    await page.setViewportSize({ width, height });
    await page.goto(base + route);
    await page.locator("main h1").first().waitFor();
    await page.evaluate(() => document.fonts.ready);
  };
  const content = page.locator("main > div:has(h1)").first();
  await open("/projects/1", 1650, 644);
  await button("Expand review column").click();
  await button("Open review for PR #89").waitFor();
  await page.getByText("Recurrent tasks").waitFor();
  await shot("board");
  await page.setViewportSize({ width: 1040, height: 720 });
  await button("Expand active sessions").click();
  await page.getByRole("button", { name: /Route API Cache nearby trailheads/ }).waitFor();
  await page.mouse.move(0, 0);
  const sessions = page.getByRole("region", { name: "Agent sessions" });
  await shot("sessions", sessions);
  await page.setViewportSize({ width: 390, height: 844 });
  await shot("sessions-phone", sessions);
  await sessions.getByRole("button", { name: /^Active agent sessions:/, expanded: true }).click();
  await page.setViewportSize({ width: 390, height: 525 });
  await page
    .getByText(tasks[3].title, { exact: true })
    .evaluate((el) => el.scrollIntoView({ inline: "center" }));
  await shot("board-phone");
  await page.setViewportSize({ width: 1264, height: 666 });
  await button("Open review for PR #89").click();
  await button("Review actions").waitFor();
  await tab("Description");
  await page.getByText("Review checklist").waitFor();
  await shot("review", content);

  await page.evaluate(() => {
    localStorage.setItem("kamacu.frontend", JSON.stringify({ name: "Office laptop", mode: "navigate" }));
  });
  await page.routeWebSocket("**/api/frontends/ws", (socket) => {
    socket.send(JSON.stringify({ type: "ready" }));
  });
  await open("/projects/1/tasks/104", 1264, 774);
  await page.locator(".xterm-screen").first().waitFor();
  await button("New bash session").waitFor();
  await shot("agent", content);
  await button("Kamacu assistant").click();
  await page.getByRole("dialog", { name: "Assistant controls" }).getByText("Connected").waitFor();
  await page.mouse.move(0, 0);
  // Keep the floating menu and its robot button legible on a phone.
  await shot("assistant", page, { x: 0, y: page.viewportSize().height - 246, width: 336, height: 246 });
  await page.keyboard.press("Escape");
  await tab("Bash 1");
  await page.mouse.move(0, 0);
  await shot("bash", content);
  await tab("Diff");
  await button("Note on new line 12 of src/trails.ts").click();
  await button("Request a change").click();
  await page
    .getByRole("textbox", { name: "Review note" })
    .fill("Check that the cached route is still current before returning it.");
  await button("Save draft").click();
  await page.getByRole("button", { name: /Review 1 draft/ }).waitFor();
  await shot("diff", content);
  await tab("Context");
  await page.getByRole("button", { name: /memory\/project/ }).click();
  await shot("context", content);
  await tab("Storage estimate");
  await page.frameLocator('iframe[title="Storage estimate"]').getByText("204 MB").waitFor();
  await shot("artifact", content);
  await button("Full screen artifact").click();
  await page.mouse.move(0, 0);
  await shot("artifact-fullscreen");
  await button("Exit full screen").click();

  await tab("Agent");
  await button("Catch up").click();
  await button("Use Wi-Fi only").waitFor();
  await page.mouse.move(0, 0);
  await shot("catch-up");
  await page.keyboard.press("Escape");
  await page.setViewportSize({ width: 1480, height: 944 });
  await button("Expand inbox sidebar").click();
  await page.getByText(feedback.question, { exact: true }).waitFor();
  await page.mouse.move(0, 0);
  await shot("sidebar");
  await button("Collapse inbox sidebar").click();
  await open("/inbox?message=tests", 1184, 800);
  await page.getByText(/Triggering rule/).click();
  await page.getByText(rule.text, { exact: true }).waitFor();
  await shot("auto-reply", content);
  messages[0] = completion;
  await open("/inbox?message=ready", 1184, 790);
  await page.getByRole("group", { name: "Completion actions" }).waitFor();
  await shot("completion", content);
  await open("/automations?view=triage&board=1", 1184, 716);
  await page.getByText(/Group new review comments/).waitFor();
  await shot("triage", content);
  await open("/workspaces/1/overview", 1440, 840);
  await page.getByText(prs[0].title).waitFor();
  await shot("overview", content);
  await page.setViewportSize({ width: 390, height: 976 });
  const incoming = page.getByRole("region", { name: "PRs awaiting your review" });
  await incoming.scrollIntoViewIfNeeded();
  await shot("overview-phone", incoming);
  await open("/activity", 1440, 840);
  await page
    .getByText(/Fix trail sorting/)
    .first()
    .waitFor();
  await shot("activity", content);
};
