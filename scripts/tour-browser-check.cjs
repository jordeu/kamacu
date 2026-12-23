// Run against Vite preview. All API and terminal traffic stays in this fixture.
// Set KAMACU_TOUR_DIR=docs/images to regenerate the guide.
// Set KAMACU_WEBSITE_DIR=website/assets instead for the high-resolution product tour.
const { chromium } = require(process.env.KAMACU_PLAYWRIGHT_PACKAGE || "playwright");
const assert = require("node:assert/strict");
const { copyFile } = require("node:fs/promises");
const path = require("node:path");
const websiteDir = process.env.KAMACU_WEBSITE_DIR;
const base = process.argv[2] || "http://localhost:4173";
// Keep the website captures in sync with the dated sample cards on the page.
const now = websiteDir ? Date.parse("2026-12-18T14:00:00Z") : Date.now();
const ago = (minutes) => new Date(now - minutes * 60000).toISOString();
const projects = ["Atlas Maps", "Route API", "Field Notes", "Trail Guide"].map((name, i) => ({
  id: i + 1,
  name,
  workspace_id: 1,
  icon_letters: name
    .split(" ")
    .map((w) => w[0])
    .join(""),
  icon_color: ["#5e719c", "#84689e", "#46776f", "#9c6b4b"][i],
  agent_id: 2,
  repo_path: "/home/sam/code/atlas",
  pinned: i < 2,
  description: "",
  github_repo: i === 1 ? "example/routes" : null,
}));
const agents = ["Claude Code", "Codex", "OpenCode", "Pi"].map((name, i) => ({
  id: i + 1,
  name,
  engine: ["claude", "codex", "opencode", "pi"][i],
  command: ["claude", "codex", "opencode", "pi"][i],
  command_available: i < 3,
  extra_params: "",
  is_system: true,
  is_default: i === 1,
  model_argument: "--model {{model}}",
  models: [],
}));
const rows = [
  ["todo", "Show elevation on the route preview"],
  ["todo", "Add keyboard shortcuts for map layers"],
  ["todo", "Write a guide to offline maps"],
  ["in_progress", "Keep saved trails available offline", "waiting"],
  ["in_progress", "Speed up map tile loading", "working"],
  ["in_progress", "Restore zoom after switching routes", "working"],
  ["in_review", "Export a route as GPX", "idle"],
  ["in_review", "Improve contrast on forest paths"],
  ["done", "Fix missing pins near the date line"],
  ["done", "Remember distance units"],
  ["done", "Group saved routes by region"],
  ["in_progress", "Cache nearby trailheads", "working", 2],
  ["in_review", "Normalize coordinates on import", "idle", 2],
  ["in_review", "Add Markdown to trip reports", null, 3],
];
const tasks = rows.map(([status, title, , project_id = 1], i) => ({
  id: 101 + i,
  status,
  title,
  project_id,
  source: "manual",
  position: i,
  agent_id: i % 2 ? 2 : 1,
  description:
    i === 3 ? "Keep saved trails available offline and test the behavior in airplane mode." : "",
  recurrent: false,
  created_at: ago(120 + i),
  updated_at: ago(3 + 5 * i),
  branch:
    status === "todo" ? null : "task/" + title.toLowerCase().replaceAll(" ", "-") + "-" + (101 + i),
  worktree_path: status === "todo" ? null : "/home/sam/.kamacu/worktrees/atlas/trail-" + (101 + i),
}));
const link = {
  task_id: 107,
  repository: "example/atlas",
  number: 86,
  url: "https://github.com/example/atlas/pull/86",
  role: "implementation",
};
tasks[6].pr_links = [link];
const pullRequest = {
  ...link,
  lifecycle: "open",
  head: "a84c190",
  fetched_at: ago(2),
  stale: false,
  ci: {
    state: "pass",
    jobs: [
      { name: "Unit tests", state: "pass" },
      { name: "Check GPX export", state: "pass" },
    ],
  },
  humans: { state: "approved", reviewers: [{ login: "mira", state: "approved" }] },
  bots: {
    state: "comments",
    reviewers: [
      { login: "reviewbot", state: "comments", findings: 2, detail: "Unresolved review threads" },
    ],
  },
};
const statuses = tasks.flatMap((t, i) =>
  rows[i][2]
    ? [
        {
          taskId: t.id,
          projectId: t.project_id,
          projectName: projects[t.project_id - 1].name,
          taskTitle: t.title,
          sessionId: "session-" + t.id,
          status: rows[i][2],
          live: true,
          source: "manual",
        },
      ]
    : [],
);
const summaries = {
  105: "Testing a smaller tile cache on slow connections.",
  106: "Saving the zoom level for each route before switching maps.",
  107: "GPX export is ready. Both checks passed on the pull request.",
  112: "Measuring cache hits for the most popular trailheads.",
  113: "Import tests passed for decimal degrees and GPS coordinates.",
};
const liveSessions = statuses.map((entry, index) => {
  const task = tasks.find((task) => task.id === entry.taskId);
  const agent = agents.find((agent) => agent.id === task.agent_id);
  const observed_at = ago([1, 2, 1, 8, 3, 12][index]);
  entry.monitor = { state: entry.status, health: "ready", observed_at };
  return {
    id: entry.sessionId, taskId: entry.taskId, label: "Agent", kind: "agent", status: "running",
    agentName: agent.name, engine: agent.engine, createdAt: ago([15, 42, 18, 83, 27, 128][index]),
  };
});
const question = {
  id: "offline",
  task_id: 104,
  project_id: 1,
  task_title: tasks[3].title,
  project_name: projects[0].name,
  session_id: "session-104",
  abstract: "Saved trails now open without a connection. Map tiles take more space than route lines.",
  origin: "observer",
  delivery_mode: "text",
  summary: "Saved trails now open offline",
  context: "A typical trip needs **40 MB** of tiles. The route itself takes less than **1 MB**.",
  question: "Should we download map tiles on Wi-Fi only?",
  options: [
    { id: "wifi", label: "Use Wi-Fi only" },
    { id: "ask", label: "Ask before each download" },
  ],
  kind: "question",
  status: "pending",
  revision: 1,
  created_at: now,
  updated_at: now,
};
const settings = Object.fromEntries(
  Object.entries({
    worktree_base: "~/.kamacu/worktrees",
    browser_notifications: "on",
    shell: "bash",
    branch_template: "task/{slug}-{id}",
    github_integration: "on",
    done_session_ttl: "24h",
    pr_review_seed: "Review PR <n> — <title>",
    custom_prompts: JSON.stringify([
      {
        title: "Check the patch",
        text: "Review the diff, run relevant tests and list anything you could not verify.",
      },
      {
        title: "Run offline tests",
        text: "Check that saved trails open in airplane mode, then run the offline suite.",
      },
    ]),
  }).map(([key, value]) => [key, { value, default: value }]),
);
settings.shell.options = ["bash", "tmux"];

// Sample user-authored artifact for the offline maps walkthrough. This fixture
// serves the preview and the renderer's ready event, with no external resources.
const storagePreview = `<!doctype html>
<meta charset="utf-8">
<style>
  body{margin:0;background:#f5f5ee;color:#153a34;font:16px system-ui}
  main{max-width:760px;margin:5vh auto;padding:24px}
  header{font-size:13px;font-weight:650;letter-spacing:1.6px;color:#36715d}
  h1{font-size:34px;margin:16px 0 8px;letter-spacing:-1px}
  p{margin:0 0 28px;color:#536c62}
  section{background:white;border:1px solid #dfe7df;border-radius:16px;margin-top:22px;padding:24px 28px}
  label,div{display:flex;justify-content:space-between;font-weight:600;align-items:center}
  input{width:100%;margin:16px 0 4px;accent-color:#216b56}
  i{display:block;background:#24755c;height:12px;border-radius:4px;margin-top:10px}
  span{font-size:14px;color:#536c62;font-weight:500}
</style>
<main>
  <header>ATLAS MAPS &nbsp; / &nbsp; STORAGE ESTIMATE</header>
  <h1>How much space do offline maps use?</h1>
  <p>Compare saved routes with and without downloadable map tiles.</p>
  <label for="trips">Saved trips <output id="count">5</output></label>
  <input id="trips" type="range" min="1" max="10" value="5">
  <section>
    <div>Route lines only <output id="routes"></output></div>
    <i style="width:2%;background:#df9256"></i>
    <div style="margin-top:24px">Routes and map tiles <output id="tiles"></output></div>
    <i></i>
    <div style="margin-top:24px"><span>Per trip &nbsp; · &nbsp; 0.8 MB for a route plus 40 MB for tiles</span></div>
  </section>
</main>
<script>
  trips.oninput = () => {
    count.value = trips.value;
    routes.value = Number((trips.value * 0.8).toFixed(1)) + " MB";
    tiles.value = Number((trips.value * 40.8).toFixed(1)) + " MB";
  };
  trips.oninput();
  parent.postMessage({kind:"kamacu-artifact-preview",status:"ready",token:new URL(location.href).searchParams.get("preview_token")},"*");
</script>`;

async function run() {
  const browser = await chromium.launch({
    executablePath: process.env.KAMACU_BROWSER_EXECUTABLE,
    // Use xterm's DOM renderer to keep the transcript visible at double density.
    args: websiteDir ? ["--disable-webgl"] : [],
  });
  try {
    const page = await browser.newPage({
      viewport: { width: 1440, height: 840 },
      deviceScaleFactor: websiteDir ? 2 : 1,
      timezoneId: websiteDir ? "UTC" : undefined,
      reducedMotion: "reduce",
    });
    page.setDefaultTimeout(10000);
    const axeScript = process.env.KAMACU_AXE_SCRIPT;
    if (axeScript) await page.addInitScript({ path: axeScript });
    const errors = [];
    page.on("pageerror", (e) => {
      errors.push(e.message);
      console.error(e.message);
    });
    let empty = !websiteDir;
    let finishFirstSave;
    const firstSave = new Promise((resolve) => {
      finishFirstSave = resolve;
    });
    const savedTemplates = [];
    const monitor = {
      profiles: [],
      default_profile_id: null,
      workspaces: [{ id: 1, name: "Personal", profile_id: null }],
      usage: {},
    };
    // Keep permission-dependent settings consistent across headless environments.
    await page.addInitScript(() => {
      window.Notification = class {
        static permission = "granted";
      };
      Object.defineProperty(navigator, "clipboard", {
        value: {
          writeText: async (text) => {
            window.copiedPath = text;
          },
        },
      });
    });
    await page.routeWebSocket("**/*", (socket) => {
      let sent = false;
      socket.onMessage(() => {
        if (sent) return;
        sent = true;
        const transcript =
          page.viewportSize().width < 500
            ? [
                "  \x1b[1;36m› Save trails for offline use\x1b[0m",
                "",
                "  \x1b[32m✓\x1b[0m Cache bookmarked routes",
                "  \x1b[32m✓\x1b[0m Read from cache offline",
                "  \x1b[32m✓\x1b[0m Test in airplane mode",
                "",
                "  \x1b[2m$ npm test -- trails\x1b[0m",
                "  \x1b[32mPASS\x1b[0m  12 tests passed",
                "",
                "  \x1b[1mOne choice before I finish\x1b[0m",
                "",
                "  Map tiles add about 40 MB per",
                "  trip. Should we download them",
                "  on Wi-Fi only?",
                "",
                "  \x1b[36m› 1. Use Wi-Fi only\x1b[0m",
                "    2. Ask before each download",
                "",
              ]
            : [
                "  \x1b[1;36m› Keep saved trails available offline\x1b[0m",
                "",
                "  I checked the trail store and found two network dependencies.",
                "  The route and its map tiles were both fetched on every visit.",
                "",
                "  \x1b[32m✓\x1b[0m Save the route when a trail is bookmarked",
                "  \x1b[32m✓\x1b[0m Read the cached route when offline",
                "  \x1b[32m✓\x1b[0m Test opening a saved trail in airplane mode",
                "",
                "  \x1b[2m$ npm test -- trails\x1b[0m",
                "  \x1b[32mPASS\x1b[0m  src/trails.test.ts    12 tests passed",
                "",
                "  \x1b[1mOne choice before I finish\x1b[0m",
                "",
                "  Map tiles add about 40 MB per trip. Should we download them",
                "  on Wi-Fi only?",
                "",
                "  \x1b[36m› 1. Use Wi-Fi only\x1b[0m",
                "    2. Ask before each download",
                "",
              ];
        socket.send(Buffer.from("0" + transcript.join("\r\n")));
      });
    });
    await page.route("**/api/**", async (route) => {
      const url = new URL(route.request().url());
      const key = url.pathname.slice(5);
      if (key === "settings/branch_template" && route.request().method() === "PUT") {
        const { value } = route.request().postDataJSON();
        savedTemplates.push(value);
        if (savedTemplates.length === 1) await firstSave;
        settings.branch_template.value = value;
        return route.fulfill({ json: settings.branch_template });
      }
      if (key === "artifact-content/storage/r1/index.html")
        return route.fulfill({ contentType: "text/html", body: storagePreview });
      if (key === "sessions/events")
        return route.fulfill({ contentType: "text/event-stream", body: ": ready\n\n" });
      if (key === "monitor/profiles") {
        const profile = { ...route.request().postDataJSON(), id: 1, revision: 1 };
        monitor.profiles.push(profile);
        return route.fulfill({ json: profile });
      }
      if (key === "monitor/selection") {
        monitor.default_profile_id = route.request().postDataJSON().profile_id;
        return route.fulfill({ status: 204 });
      }
      const active = liveSessions.find((session) => key === "tasks/" + session.taskId);
      if (active) {
        const task = tasks.find((task) => task.id === active.taskId);
        const summary = summaries[task.id];
        const { observed_at } = statuses.find((entry) => entry.sessionId === active.id).monitor;
        return route.fulfill({ json: {
          ...task, model: active.engine === "codex" ? "gpt-5.4" : "claude-sonnet-4-6",
          observed_work: summary ? [{ session_id: active.id, summary, observed_at, stale: now - Date.parse(observed_at) > 300000 }] : [],
        } });
      }
      const data = {
        projects: empty ? [] : projects,
        workspaces: [{ id: 1, name: "Personal", is_default: true, usage_panels: [] }],
        pending: { state: "idle" },
        agents,
        assistant: { agent: agents[1], prompts: { 2: "/voice" } },
        "assistant/context": { items: [], selected: [], use_defaults: true, instructions: "" },
        "artifact-sharing/overview": { target: { service_url: "https://kamacu.dev" }, shares: [] },
        update: { current: "1.25.0", automatic_checks: true, stage: "idle" },
        "agents/status": empty ? [] : statuses,
        settings,
        "github/status": { gh_available: true },
        telegram: { enabled: false, bot: "" },
        "projects/1/tasks": tasks.filter((t) => t.project_id === 1),
        "projects/1/task-pr-statuses": { statuses: [pullRequest] },
        tasks: tasks.filter((t) => url.searchParams.getAll("status").includes(t.status)),
        "tasks/104/artifacts": [
          {
            id: "storage",
            task_id: 104,
            title: "Storage estimate",
            revision: "r1",
            created_at: ago(5),
            updated_at: ago(5),
          },
        ],
        "inbox/offline": question,
        "inbox/catch-up": empty ? [] : [question],
        sessions: empty || url.searchParams.has("scope") ? [] : liveSessions.filter(
          (session) => !url.searchParams.has("task_id") || String(session.taskId) === url.searchParams.get("task_id"),
        ),
        "tasks/104/diff": {
          base: "main",
          mergeBase: "baseline",
          totals: { files: 2, additions: 7, deletions: 1, uncommitted: 2, unpushed: 0 },
          files: [
            {
              path: "src/trails.ts",
              status: "modified",
              hash: "abc",
              reviewHash: "abc",
              additions: 3,
              deletions: 1,
              uncommitted: true,
              hunks: [
                {
                  header: "@@ -10,3 +10,5 @@",
                  lines: [
                    { kind: "context", text: " export async function openTrail(id: string) {" },
                    { kind: "del", text: "-  return fetchTrail(id);" },
                    { kind: "add", text: "+  const saved = await trailStore.get(id);" },
                    { kind: "add", text: "+  if (saved) return saved;" },
                    { kind: "add", text: "+  return fetchTrail(id);" },
                    { kind: "context", text: " }" },
                  ],
                },
              ],
            },
            {
              path: "src/trails.test.ts",
              status: "modified",
              hash: "def",
              reviewHash: "def",
              additions: 4,
              deletions: 0,
              uncommitted: true,
              hunks: [
                {
                  header: "@@ -18,1 +18,5 @@",
                  lines: [
                    { kind: "context", text: ' describe("saved trails", () => {' },
                    { kind: "add", text: '+  it("opens a saved trail offline", async () => {' },
                    { kind: "add", text: "+    await trailStore.set(trail.id, trail);" },
                    { kind: "add", text: "+    expect(await openTrail(trail.id)).toEqual(trail);" },
                    { kind: "add", text: "+  });" },
                  ],
                },
              ],
            },
          ],
        },
        integrations: agents.map((a, i) => ({
          engine: a.engine,
          available: i < 3,
          enabled: i < 2,
          managed: i < 2,
          mcp: i < 2 ? "registered" : "missing",
        })),
        "projects/2/pull-requests": {
          state: "ok",
          stale: false,
          fetchedAt: ago(1),
          prs: ["Validate elevation samples", "Support multi-day itineraries"].map((title, i) => ({
            number: 84 - i,
            title,
            author: ["mira", "alex"][i],
            updatedAt: ago(10 + 30 * i),
            checks: i ? "pending" : "pass",
            url: "https://github.com/example/routes/pull/" + (84 - i),
          })),
          reviewed: [],
        },
        inbox: { items: empty ? [] : [question], pending_count: empty ? 0 : 1, has_more: false },
        "notifications/status": { pending_count: 0, processing: null },
        "notifications/rules": [{ id: "rules", revision: 1, status: "active", rules: [] }],
        "inbox-agent/config": {
          profile_id: 1,
          revision: 1,
          rules: [
            {
              id: "wifi",
              text: "For offline map downloads, choose Wi-Fi only when that option is available.",
              enabled: true,
            },
            {
              id: "tests",
              text: "When asked which test suite to run, request the offline tests first.",
              enabled: false,
            },
          ],
          context_bytes: 1500000,
          output_tokens: 4000,
          timeout_seconds: 300,
        },
        "automations/activity": { items: [], has_more: false },
        worktrees: {
          counts: { total: 3, orphaned: 0 },
          projects: [
            {
              project_id: 1,
              project_name: "Atlas Maps",
              icon_letters: "AM",
              icon_color: "#5e719c",
              worktrees: tasks.slice(3, 6).map((t, i) => ({
                task_id: t.id,
                repo: projects[0].repo_path,
                path: t.worktree_path,
                classification: "referenced",
                association: t.title,
                branch: t.branch,
                dirty: i === 0 ? 2 : 0,
                unpushed: i === 1 ? 1 : 0,
                stash: 0,
                sessions: 1,
              })),
            },
          ],
        },
        monitor,
        "tasks/104/context": {
          entries: [
            { kind: "memory", id: "m1", path: "memory/project.md", available: true, scope: "project" },
            {
              kind: "skill",
              id: "s1",
              display_name: "map-tests",
              path: "skills/map-tests/SKILL.md",
              scope: "project",
              available: true,
              description: "Exercise offline routes and tile loading on a simulated slow connection.",
            },
            {
              kind: "skill",
              id: "s2",
              display_name: "review-changes",
              path: "skills/review-changes/SKILL.md",
              scope: "workspace",
              available: true,
              description: "Check a change against the shared accessibility and performance guidelines.",
            },
          ],
        },
        "tasks/104/context/m1": {
          text: "Run npm test before handing off changes.\nUse the mock tile server in tests so the suite runs offline.",
          truncated: false,
        },
        activity: {
          tasks: tasks
            .filter((t) => t.status === "done")
            .map((t, i) => ({
              id: t.id,
              title: t.title,
              projectId: 1,
              projectName: "Atlas Maps",
              doneAt: ago(i * 1440 + 30),
            })),
          reviews: {
            state: "ok",
            stale: false,
            fetchedAt: ago(2),
            prs: [
              {
                number: 79,
                title: "Fix trail sorting",
                completedAt: ago(1620),
                repo: "example/routes",
                url: "https://github.com/example/routes/pull/79",
                projectName: "Route API",
                projectId: 2,
              },
            ],
          },
          stats: {
            taskCount: 3,
            reviewCount: 1,
            cycle: { n: 3, min: 1800, max: 14400, median: 7200 },
            dwellInProgress: { n: 3, min: 1200, max: 10800, median: 5400 },
            dwellInReview: { n: 3, min: 600, max: 3600, median: 1800 },
          },
        },
        global: {
          root_exists: true,
          root_path: "/home/sam/.kamacu/scratchpad",
          agent: agents[1],
          agent_id: 2,
          live: { agent: 0, bash: 0, tmux: 0 },
        },
      };
      await route.fulfill({ json: data[key] ?? (key.endsWith("pr-statuses") ? { statuses: [] } : []) });
    });
    async function shot(name, locator = page, clip) {
      await page.waitForTimeout(300);
      assert.deepEqual(errors, []);
      assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth));
      if (axeScript) {
        const violations = await page.evaluate(async () => {
          const result = await window.axe.run(document, {
            runOnly: { type: "tag", values: ["wcag2a", "wcag2aa", "wcag21a", "wcag21aa", "wcag22aa"] },
            resultTypes: ["violations"],
          });
          return result.violations.map(({ id, nodes }) => [id, nodes.map((node) => node.target)]);
        });
        assert.deepEqual(violations, [], `${name} accessibility issues: ${JSON.stringify(violations)}`);
      }
      const dir = websiteDir || process.env.KAMACU_TOUR_DIR;
      if (dir)
        await locator.screenshot({
          path: path.join(dir, name + ".png"),
          clip,
          animations: "disabled",
          caret: "hide",
        });
    }
    if (websiteDir) {
      await page.clock.setFixedTime(now);
      settings.notification_auto_process = { value: "20m", default: "off" };
      monitor.profiles.push({ id: 1, revision: 1, name: "Local CLI", provider: "codex_cli" });
      monitor.default_profile_id = 1;
      await require("./website-tour.cjs")({ page, base, shot, projects, tasks, question, ago });
      assert.deepEqual(errors, []);
      // The static site ships on its own, so include the Android guide's captures.
      for (const image of ["android-companion.png", "android-companion-catch-up.png"]) {
        await copyFile(path.join(__dirname, "../docs/images", image), path.join(websiteDir, image));
      }
      console.log("Website tour checks passed");
      return;
    }
    await page.goto(base);
    await page.locator("main").getByRole("button", { name: "Add project" }).waitFor();
    await page.getByText("Set up monitoring", { exact: true }).waitFor();
    await shot("welcome");
    await page.getByText("Set up monitoring", { exact: true }).click();
    await page.getByRole("button", { name: "Add model profile" }).click();
    const profile = page.getByRole("dialog", { name: "Add model profile" });
    await profile.getByLabel("Name", { exact: true }).fill("My Codex login");
    await profile.getByLabel("Connection").selectOption("codex_cli");
    await profile.getByRole("button", { name: "Test connection" }).click();
    await profile.getByText("Connection test passed.").waitFor();
    await shot("profile", profile);
    await profile.getByRole("button", { name: "Save", exact: true }).click();
    await profile.waitFor({ state: "hidden" });
    assert.equal(monitor.default_profile_id, null);
    await page.getByLabel(/Global monitoring model/).selectOption("1");
    await page.getByText("Monitoring model updated.").waitFor();
    await shot("monitoring", page.getByRole("dialog"));
    await page.getByRole("button", { name: "Done", exact: true }).click();
    await page.getByText("Set up monitoring", { exact: true }).waitFor({ state: "hidden" });
    await page.locator("main").getByRole("button", { name: "Add project" }).click();
    const dialog = page.getByRole("dialog");
    await dialog.getByLabel("Repository path").fill("/home/sam/code/atlas");
    assert.equal(await dialog.getByLabel("Name", { exact: true }).inputValue(), "atlas");
    await dialog.getByLabel("Name", { exact: true }).fill("Atlas Maps");
    await dialog.getByLabel("Coding agent").selectOption("2");
    await shot("project", dialog);
    await dialog.getByRole("radio", { name: "GitHub repo" }).check();
    await dialog.getByLabel("Repository", { exact: true }).fill("example/atlas");
    assert.equal(await dialog.getByLabel("Name", { exact: true }).inputValue(), "Atlas Maps");
    empty = false;
    await page.goto(base + "/projects/1");
    await page.getByText(tasks[0].title, { exact: true }).waitFor();
    await page.getByRole("article", { name: "Task #104", exact: true }).getByText("Codex").waitFor();
    await shot("board");
    await page.getByRole("button", { name: "Expand active sessions" }).click();
    await page.getByRole("button", { name: "Route API Cache nearby trailheads" }).waitFor();
    await shot("sessions");
    const maximize = page.getByRole("button", { name: "Maximize active sessions" });
    const minimize = page.getByRole("button", { name: "Minimize active sessions" });
    await maximize.click();
    await page.waitForURL("**/active-sessions");
    const cards = page.getByRole("article");
    await page.getByText(summaries[105]).waitFor();
    assert.equal(await cards.count(), liveSessions.length);
    assert.equal(await page.getByRole("region", { name: "Agent sessions" }).count(), 0);
    await cards.first().getByRole("link", { name: /Open Inbox question/ }).waitFor();
    await shot("active-sessions");
    await page.setViewportSize({ width: 1920, height: 1080 });
    await shot("tv-active-sessions");
    await page.setViewportSize({ width: 390, height: 844 });
    await shot("mobile-active-sessions");
    await cards.first().getByRole("button", { name: /Stop session/ }).click();
    await page.getByRole("alertdialog").waitFor();
    await page.keyboard.press("Escape");
    await page.getByRole("alertdialog").waitFor({ state: "hidden" });
    await cards.first().getByRole("link", { name: /Open Inbox question/ }).click();
    await page.waitForURL("**/inbox?message=offline");
    await page.goBack();
    await cards.first().getByRole("link", { name: /Open task/ }).click();
    await page.getByRole("tab", { name: "Description", selected: true }).waitFor();
    await page.goBack();
    await cards.first().getByRole("link", { name: /Open terminal/ }).click();
    await page.getByRole("tab", { name: /Agent/, selected: true }).waitFor();
    await page.goBack();
    await page.setViewportSize({ width: 320, height: 640 });
    await page.getByText(summaries[105]).waitFor();
    assert.deepEqual(await cards.evaluateAll((items) => items.filter((el) =>
      el.scrollWidth > el.clientWidth || el.getBoundingClientRect().right > innerWidth,
    ).map((el) => el.getAttribute("aria-label"))), []);
    await minimize.click();
    await page.waitForURL("**/projects/1");
    await page.setViewportSize({ width: 1440, height: 840 });
    await maximize.click();
    await minimize.waitFor();
    await page.keyboard.press("Escape");
    await page.waitForURL("**/projects/1");
    await maximize.waitFor();
    assert.ok(await maximize.evaluate((button) => button === document.activeElement));
    // A bookmark has no in-app return entry. Restore to the current workspace.
    await page.goto(base + "/active-sessions");
    await page.getByText(summaries[105]).waitFor();
    await minimize.click();
    await page.waitForURL("**/projects/1");
    await page.getByRole("button", { name: "Collapse active sessions" }).click();
    await page
      .getByRole("button", { name: /Show PR status overview/ })
      .first()
      .hover();
    const overview = page.getByRole("dialog", { name: "example/atlas PR 86 status overview" });
    await overview.getByText("@mira", { exact: true }).waitFor();
    await shot("pull-request", overview);
    await page.keyboard.press("Escape");
    await page.getByRole("button", { name: "Project menu: Atlas Maps", exact: true }).click();
    await page.getByRole("menuitem", { name: "Project settings" }).click();
    await page.getByLabel("GitHub repository").fill("example/atlas");
    await page.getByRole("heading", { name: "Project settings" }).click();
    await shot("project-settings", page.getByRole("dialog"));
    await page.keyboard.press("Escape");
    const search = page.getByRole("searchbox");
    await search.fill("saved trails");
    await page.getByText("1 task", { exact: true }).waitFor();
    await search.fill("GPX");
    await page.getByRole("button", { name: /Needs input/ }).click();
    await page.getByText("No matching tasks").waitFor();
    await search.fill("");
    await page.getByText(tasks[3].title, { exact: true }).waitFor();
    await page.getByRole("button", { name: "Clear filters" }).click();
    await page.keyboard.press("n");
    await page.getByPlaceholder("Task title").fill(tasks[3].title);
    await page
      .getByPlaceholder("Description (markdown)")
      .fill(
        "Keep saved trails available offline.\n\n- Show a saved route without a network connection.\n- Test opening it in airplane mode.",
      );
    const sendDescription = page.getByRole("checkbox", { name: "Send description on Create & Start" });
    assert.equal(await sendDescription.isChecked(), false);
    await sendDescription.check();
    await shot("new-task", page.getByRole("dialog"));
    await page.getByLabel("Agent", { exact: true }).selectOption({ label: "Pi" });
    await page.getByText(/can’t find the command for Pi/).waitFor();
    assert.equal(await sendDescription.isChecked(), false);
    await page.getByRole("button", { name: "Check again" }).click();
    await page.getByLabel("Agent", { exact: true }).selectOption({ label: "Codex" });
    assert.equal(await page.getByText(/can’t find the command/).count(), 0);
    await sendDescription.check();
    await page.keyboard.press("Escape");
    await page.keyboard.press("n");
    assert.equal(await sendDescription.isChecked(), false);
    await page.keyboard.press("Escape");
    const taskButton = page.getByRole("button", { name: tasks[3].title, exact: true });
    await taskButton.press("Space");
    await page.locator(".cursor-grabbing").waitFor();
    await page.keyboard.press("Escape");
    await page.locator(".cursor-grabbing").waitFor({ state: "hidden" });
    await taskButton.press("Enter");
    await page.waitForURL("**/projects/1/tasks/104");
    await page.locator(".xterm-screen").first().waitFor();
    await shot("terminal");
    await page.getByRole("button", { name: "Agent actions", exact: true }).click();
    await page.getByRole("menuitem", { name: "Send description" }).waitFor();
    await shot("agent-actions", page.getByRole("menu"));
    await page.keyboard.press("Escape");
    await page.getByRole("button", { name: "Expand inbox sidebar" }).click();
    await page.getByText(question.question, { exact: true }).first().waitFor();
    await shot("sidebar");
    await page.getByRole("button", { name: "Collapse inbox sidebar" }).click();
    await page.getByRole("tab", { name: "Diff", exact: true }).click();
    await page.getByText("  const saved = await trailStore.get(id);", { exact: true }).first().waitFor();
    await shot("diff");
    await page.getByRole("button", { name: /Change status of Keep saved trails/ }).click();
    await page.getByRole("menuitemradio", { name: "In Review" }).waitFor();
    await shot("task-status", page.getByRole("menu"));
    await page.keyboard.press("Escape");
    await page.getByRole("tab", { name: "Context", exact: true }).click();
    await page.getByRole("button", { name: /memory\/project/ }).click();
    await page.getByText(/mock tile server/).waitFor();
    await shot("context");
    await page.getByRole("tab", { name: "Storage estimate", exact: true }).click();
    const preview = page.frameLocator('iframe[title="Storage estimate"]');
    await preview.getByText("204 MB", { exact: true }).waitFor();
    await shot("artifact");
    await preview.getByRole("slider").press("ArrowRight");
    await preview.getByText("244.8 MB", { exact: true }).waitFor();
    await page.getByRole("button", { name: "Copy path to worktree" }).click();
    assert.equal(await page.evaluate(() => window.copiedPath), tasks[3].worktree_path);
    const storageTab = page.getByRole("tab", { name: "Storage estimate", exact: true });
    const removeStorage = page.getByRole("button", { name: "Remove Storage estimate" });
    await storageTab.press("F2");
    await page.getByRole("textbox", { name: "Rename Storage estimate" }).fill("Discard this change");
    await page.keyboard.press("Escape");
    await storageTab.waitFor();
    assert.equal(await storageTab.evaluate((el) => el === document.activeElement), true);
    for (const width of [1440, 390, 320]) {
      await page.setViewportSize({ width, height: 840 });
      await removeStorage.scrollIntoViewIfNeeded();
      const tabBox = await storageTab.boundingBox();
      const actionBox = await removeStorage.boundingBox();
      assert.ok(actionBox.width >= 24 && actionBox.x >= tabBox.x);
      assert.ok(actionBox.x + actionBox.width <= tabBox.x + tabBox.width + 1);
      assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth));
      await preview.getByText("244.8 MB", { exact: true }).waitFor();
    }
    await page.setViewportSize({ width: 1440, height: 840 });
    for (const [name, route] of Object.entries({
      overview: "workspaces/1/overview",
      inbox: "inbox?message=offline",
      activity: "activity",
      cleanup: "settings?section=cleanup",
      settings: "settings",
      prompts: "settings?section=prompts",
      agents: "settings?section=agents",
      integrations: "settings?section=agents&agent=integrations",
      automations: "automations?view=reply",
    })) {
      await page.goto(base + "/" + route);
      await page.locator("main h1").first().waitFor();
      if (name === "activity")
        await page.getByText("Fix trail sorting", { exact: false }).first().waitFor();
      await shot(name);
      if (name === "agents") {
        assert.equal(await page.getByText("Command found").count(), 3);
        assert.equal(await page.getByText("Command missing").count(), 1);
        await page.getByRole("button", { name: "Configure Claude Code" }).click();
        await page.getByLabel("Model discovery executable", { exact: true }).waitFor();
        await page.keyboard.press("Escape");
        await page.getByRole("button", { name: "Configure Codex" }).click();
        await shot("configure-agent", page.getByRole("dialog"));
        await page.keyboard.press("Escape");
      }
    }
    await page.goto(base + "/settings");
    const finder = page.getByRole("searchbox", { name: "Find a setting" });
    await finder.fill("model");
    await finder.press("ArrowDown");
    await page.getByRole("button", { name: "Model profiles Agents", exact: false }).waitFor();
    assert.match(await page.locator(":focus").innerText(), /Model profiles/);
    await page.keyboard.press("Escape");
    assert.equal(await finder.inputValue(), "");
    await finder.fill("mcp");
    await finder.press("Enter");
    await page.getByRole("heading", { name: "Kamacu integrations" }).waitFor();
    await finder.fill("android apk");
    await finder.press("Enter");
    const companion = page.getByRole("region", { name: "Android companion app" });
    await page.locator("#android-companion:focus").waitFor();
    const latest = companion.getByRole("link", { name: "Latest release on GitHub" });
    assert.equal(await latest.getAttribute("href"), "https://github.com/jordeu/kamacu/releases/latest");
    assert.equal(await latest.getAttribute("target"), "_blank");
    await companion.getByRole("link", { name: "Download APK v1.25.0" }).waitFor();
    await shot("android-companion-settings");
    await finder.fill("branch");
    await finder.press("Enter");
    await page.getByLabel("Branch name template").waitFor();
    await page.locator("#setting-branch_template:focus").waitFor();
    const template = page.getByLabel("Branch name template");
    const firstRequest = page.waitForRequest("**/api/settings/branch_template");
    await template.fill("first/{slug}-{id}");
    await template.press("Enter");
    await firstRequest;
    await template.fill("next/{slug}-{id}");
    const saved = page.waitForResponse("**/api/settings/branch_template");
    finishFirstSave();
    await saved;
    await page
      .locator("#setting-branch_template")
      .getByRole("button", { name: "Reset to default" })
      .waitFor();
    assert.equal(await template.inputValue(), "next/{slug}-{id}");
    await template.press("Enter");
    await page.locator("#setting-branch_template").getByText("Saved").waitFor();
    await template.fill("discard/{slug}-{id}");
    await template.press("Escape");
    assert.equal(await template.inputValue(), "next/{slug}-{id}");
    assert.deepEqual(savedTemplates, ["first/{slug}-{id}", "next/{slug}-{id}"]);
    await finder.fill("shell");
    await finder.press("Enter");
    await page.locator("#setting-shell:focus").waitFor();
    await page.setViewportSize({ width: 390, height: 884 });
    await finder.fill("telegram");
    await finder.press("Enter");
    await page.getByLabel("Bot token").waitFor();
    await finder.fill("companion");
    await finder.press("Enter");
    await companion.waitFor();
    assert.ok(await companion.evaluate((el) => el.scrollWidth <= el.clientWidth));
    await shot("mobile-android-companion-settings");
    await page.goto(base + "/projects/1");
    await page.getByText(tasks[0].title, { exact: true }).waitFor();
    await shot("mobile");
    await page.goto(base + "/inbox?message=offline");
    await page
      .getByRole("button", { name: "Ask before each download", exact: true })
      .scrollIntoViewIfNeeded();
    await shot("mobile-inbox");
    await page.goto(base + "/projects/1/tasks/104");
    await page.locator(".xterm-screen").first().waitFor();
    await page.getByRole("button", { name: "Full screen terminal" }).click();
    await page.getByRole("button", { name: "Show helper keyboard" }).click();
    await page.getByRole("group", { name: "Terminal helper keyboard" }).waitFor();
    await shot("mobile-terminal");
    // Simulate an open tab requesting an old page bundle after a server update.
    // The sidebar must remain usable and a reload must recover the view.
    await page.setViewportSize({ width: 1440, height: 840 });
    await page.goto(base + "/projects/1");
    await page.getByText(tasks[0].title, { exact: true }).waitFor();
    const settingsBundle = /\/assets\/SettingsPage-[\w-]+\.js$/;
    await page.route(settingsBundle, (route) => route.fulfill({ status: 404, body: "Version changed" }));
    await page.getByRole("link", { name: "Settings", exact: true }).click();
    await page.getByRole("button", { name: "Reload page" }).waitFor();
    await page.getByRole("link", { name: "Workspace overview" }).click();
    await page.getByLabel("Workspace board").waitFor();
    await page.getByRole("link", { name: "Settings", exact: true }).click();
    await page.unroute(settingsBundle);
    await page.getByRole("button", { name: "Reload page" }).click();
    await page.getByLabel("Branch name template").waitFor();
    assert.equal(
      await page.getByRole("link", { name: "Settings guide" }).getAttribute("href"),
      "https://github.com/jordeu/kamacu/blob/master/docs/settings.md",
    );
    assert.deepEqual(errors, []);
    console.log("Tour checks passed");
  } finally {
    await browser.close();
  }
}
run().catch((error) => {
  console.error(error);
  process.exitCode = 1;
});
