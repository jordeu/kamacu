// Run after make build. No existing Kamacu server, project, CLI, or credentials are used.
const { chromium } = require(process.env.KAMACU_PLAYWRIGHT_PACKAGE || "playwright");
const assert = require("node:assert/strict");
const { execFileSync, spawn } = require("node:child_process");
const { once } = require("node:events");
const { existsSync, mkdtempSync, readFileSync, rmSync, writeFileSync } = require("node:fs");
const http = require("node:http");
const os = require("node:os");
const path = require("node:path");
const { setTimeout: delay } = require("node:timers/promises");

const binary = path.resolve(process.argv[2] || "bin/kamacu");
async function run() {
  assert.ok(existsSync(binary), "Build Kamacu first or pass the path to a built binary.");
  const home = mkdtempSync(path.join(os.tmpdir(), "kamacu-first-run-"));
  const repo = path.join(home, "Example");
  const cli = path.join(home, "claude");
  const env = { HOME: home, PATH: home + ":/usr/bin:/bin", LANG: "C.UTF-8" };
  const git = (...args) => execFileSync("git", args, { env });
  const endpoint = http.createServer((_, res) => res.writeHead(503).end());
  let browser, server, base;
  async function stop(signal = "SIGTERM") {
    if (server && server.exitCode === null && server.signalCode === null) {
      const closed = once(server, "close");
      server.kill(signal);
      await closed;
    }
  }
  try {
    git("init", "-q", "-b", "main", repo);
    writeFileSync(path.join(repo, "README.md"), "# Sample");
    git("-C", repo, "add", "README.md");
    git(
      "-C",
      repo,
      "-c",
      "user.name=Demo",
      "-c",
      "user.email=demo@example.org",
      "commit",
      "-qm",
      "Initial",
    );
    // Match the CLI prompt and the progress line used by the session API tests.
    writeFileSync(
      cli,
      `#!/bin/bash
[ -t 0 ] || exit 0
stty -echo
echo "$$" >> "$HOME/launches"
printf '%s' "$PWD" > "$HOME/agent-folder"
printf '%s' "$KAMACU_HOOK_TOKEN" > "$HOME/credential"
printf '❯ '
IFS= read -rt 60 first || exit 1
printf '%s' "$first" > "$HOME/received"
printf '\\n✻ Thinking… (2s)\\n'
while IFS= read -rt 60 more; do echo "$more" >> "$HOME/received"; done
`,
      { mode: 0o700 },
    );
    endpoint.listen(0, "127.0.0.1");
    await once(endpoint, "listening");
    const reserve = http.createServer().listen(0, "127.0.0.1");
    await once(reserve, "listening");
    const addr = "127.0.0.1:" + reserve.address().port;
    base = "http://" + addr;
    await new Promise((resolve) => reserve.close(resolve));
    const read = async (url) => {
      const response = await fetch(base + "/api/" + url);
      assert.ok(response.ok, url);
      return response.json();
    };
    async function start() {
      server = spawn(binary, ["serve", "--addr", addr, "--no-integration-sync", "--claude-bin", cli], {
        env,
        cwd: home,
        stdio: "ignore",
      });
      await once(server, "spawn");
      for (let i = 0; i < 80; i++) {
        assert.equal(server.exitCode, null, "Kamacu server exited");
        if (
          await fetch(base + "/api/healthz")
            .then((response) => response.ok)
            .catch(() => false)
        )
          return;
        await delay(100);
      }
      throw Error("Kamacu did not start");
    }

    browser = await chromium.launch({ executablePath: process.env.KAMACU_BROWSER_EXECUTABLE });
    const page = await browser.newPage({ viewport: { width: 1280, height: 800 } });
    const errors = [];
    const launches = [];
    page.on("pageerror", (error) => errors.push(error.message));
    page.on("request", (r) => {
      if (r.url().endsWith("/api/sessions") && r.method() === "POST") launches.push(r.postDataJSON());
    });
    page.setDefaultTimeout(10000);
    await start();
    await page.goto(base);
    const button = (name) => page.getByRole("button", { name, exact: true });
    async function checkGuide(name, target) {
      const link = page.getByRole("link", { name });
      await link.waitFor();
      assert.equal(
        await link.getAttribute("href"),
        "https://github.com/jordeu/kamacu/blob/master/docs/" + target,
      );
      assert.equal(await link.getAttribute("target"), "_blank");
      assert.match(await link.getAttribute("rel"), /noreferrer/);
    }
    await button("Skip setup").click();
    await button("Set up monitoring").waitFor();
    await checkGuide("Visual tour", "tour.md");
    await page.locator("main").getByRole("button", { name: "Add project" }).click();
    await page.getByLabel("Repository path").fill(repo);
    await page.getByLabel("Coding agent", { exact: true }).selectOption({ label: "Codex" });
    await page.getByRole("dialog").getByRole("button", { name: "Add project" }).click();
    await checkGuide("First task guide", "getting-started.md#start-a-task-and-verify-it");
    await button("Create your first task").click();
    const agents = await read("agents");
    assert.equal(agents.find((a) => a.engine === "claude").command_available, true);
    assert.equal((await read("projects"))[0].agent_id, agents.find((a) => a.engine === "codex").id);

    const description = page.getByPlaceholder("Description (markdown)");
    const send = page.getByRole("checkbox", { name: "Send description on Create & Start" });
    await page.getByPlaceholder("Task title").fill("Review the readme");
    await description.fill("Check the title");
    assert.equal(await send.isChecked(), false);
    await send.check();
    await button("Set up monitoring").waitFor();
    assert.equal(await button("Create & Start").isEnabled(), false);
    await button("Set up monitoring").click();
    await checkGuide("Setup guide", "getting-started.md#choose-a-monitoring-model");
    await button("Add model profile").click();
    const editor = page.getByRole("dialog", { name: "Add model profile" });
    await editor.getByLabel("Name", { exact: true }).fill("Test endpoint");
    await editor.getByLabel("Connection").selectOption("openai_compatible");
    await editor.getByLabel("Model", { exact: true }).fill("local");
    await editor
      .getByPlaceholder("http://localhost:11434/v1")
      .fill("http://127.0.0.1:" + endpoint.address().port + "/v1");
    await editor.getByRole("button", { name: "Save", exact: true }).click();
    await page.getByLabel(/Global monitoring model/).selectOption({ label: "Test endpoint" });
    await page.getByText("Monitoring model updated.").waitFor();
    await button("Done").click();
    assert.equal(await page.getByPlaceholder("Task title").inputValue(), "Review the readme");
    assert.equal(await button("Create & Start").isEnabled(), true);
    await button("Create task").click();
    const savedCard = page.getByRole("article").filter({ has: button("Review the readme") });
    await savedCard.getByText("Codex").waitFor();
    assert.equal(await savedCard.getByText("Exited").count(), 0, "Saving did not run a session");
    assert.equal(launches.length, 0);
    const [task] = await read("projects/1/tasks");
    assert.ok(existsSync(path.join(task.worktree_path, "README.md")));
    await button("Review the readme").click();
    await button("Start agent").waitFor();
    await page.getByText("Start or resume an agent").waitFor();
    assert.equal(await page.getByRole("img", { name: /Agent status: exited/ }).count(), 0);
    await page.setViewportSize({ width: 390, height: 844 });
    for (const [name, value] of [
      ["In Review", "in_review"],
      ["Done", "done"],
    ]) {
      await page.getByRole("button", { name: /Change status of Review the readme/ }).click();
      const response = page.waitForResponse((r) => r.url().endsWith("/move"));
      await page.getByRole("menuitemradio", { name, exact: true }).click();
      assert.equal((await response).status(), 200);
      if (name === "Done") await button("Keep worktree").click();
      const updated = await read("tasks/" + task.id);
      assert.equal(updated.status, value);
      assert.ok(existsSync(path.join(updated.worktree_path, "README.md")));
    }

    await page.goto("about:blank");
    await stop();
    await start();
    await page.goto(base);
    await savedCard.getByText("Codex").waitFor();
    assert.equal(await savedCard.getByText("Exited").count(), 0);
    assert.equal((await read("tasks/" + task.id)).status, "done");
    await button("New task").click();
    await page.getByPlaceholder("Task title").fill("Review the tests");
    await description.fill("Inspect the tests");
    assert.equal(await send.isChecked(), false);
    await send.check();
    await page.getByLabel("Agent", { exact: true }).selectOption({ label: "Claude Code" });
    assert.equal(await send.isChecked(), false);
    await send.check();
    await button("Create & Start").click();
    await page.getByText("Description sent. The agent has started working.").waitFor();
    await button("Dismiss description status").click();
    await page.reload();
    await button("Agent actions").waitFor();
    assert.deepEqual(launches, [{ task_id: task.id + 1, kind: "agent", send_description: true }]);
    assert.equal(
      readFileSync(path.join(home, "received"), "utf8"),
      "\x1b[200~Inspect the tests\x1b[201~",
    );
    const [agent] = await read("sessions?task_id=" + (task.id + 1));
    const pid = readFileSync(path.join(home, "launches"), "utf8");
    assert.match(pid, /^\d+\n$/);
    const headers = { "X-Kamacu-Token": readFileSync(path.join(home, "credential"), "utf8") };
    assert.equal((await fetch(base + "/api/presence", { headers })).status, 200);
    await page.locator(".xterm-helper-textarea").waitFor({ state: "attached" });
    await stop("SIGKILL");
    await page.getByText("Connection lost. Reconnecting…").waitFor();
    // Let background queries fail and exhaust the short reconnect delays.
    // Keep the tab open so a page reload cannot mask a failed reconnect.
    const waiting = page.getByText("Waiting for Kamacu.");
    await waiting.waitFor({ timeout: 30000 });
    await start();
    const [restored] = await read("sessions?task_id=" + (task.id + 1));
    assert.equal(restored.id, agent.id);
    assert.equal(restored.createdAt, agent.createdAt);
    assert.equal(restored.status, "running");
    assert.equal((await fetch(base + "/api/presence", { headers })).status, 200);
    assert.equal((await fetch(base + "/api/presence", { headers: { "X-Kamacu-Token": "invalid" } })).status, 401);
    assert.equal((await fetch(base + "/api/sessions", {
      method: "POST",
      body: JSON.stringify({ task_id: task.id + 1, kind: "agent" }),
    })).status, 409);
    await waiting.waitFor({ state: "hidden", timeout: 25000 });
    await page.locator(".xterm-helper-textarea").focus();
    await page.keyboard.type("after restart");
    await page.keyboard.press("Enter");
    for (let i = 0; i < 50 && !readFileSync(path.join(home, "received"), "utf8").includes("after restart"); i++) {
      await delay(100);
    }
    assert.equal(readFileSync(path.join(home, "received"), "utf8"), "\x1b[200~Inspect the tests\x1b[201~after restart\n");
    assert.equal(readFileSync(path.join(home, "launches"), "utf8"), pid);
    assert.equal(launches.length, 1);
    const stopURL = base + "/api/sessions/" + agent.id + "/stop";
    assert.equal((await fetch(stopURL, { method: "POST" })).status, 202);
    for (let i = 0; i < 100 && (await read("sessions/" + agent.id)).status !== "exited"; i++) {
      await delay(100);
    }
    assert.equal((await read("sessions/" + agent.id)).status, "exited");
    assert.equal((await fetch(base + "/api/presence", { headers })).status, 401);

    // Start from scratch without a checkout, including after switching
    // away from a partially filled local path.
    await page.setViewportSize({ width: 1280, height: 800 });
    await button("Add project").click();
    const add = page.getByRole("dialog", { name: "Add project" });
    await add.getByLabel("Repository path").fill(repo);
    const scratch = add.getByRole("radio", { name: "From scratch" });
    await page.keyboard.press("Shift+Tab");
    await page.keyboard.press("ArrowRight");
    assert.ok(await scratch.isChecked());
    assert.ok(await scratch.evaluate((radio) => document.activeElement === radio));
    await page.keyboard.press("ArrowLeft");
    assert.equal(await add.getByLabel("Repository path").inputValue(), repo);
    await scratch.check();
    assert.equal(await add.getByLabel("Repository path").count(), 0);
    const name = add.getByLabel("Name", { exact: true });
    assert.ok(await name.evaluate((input) => document.activeElement === input));
    assert.equal(await name.inputValue(), "");
    await name.fill("   ");
    const create = add.getByRole("button", { name: "Add project" });
    assert.ok(await create.isDisabled());
    await name.fill("  My prototype  ");
    const [request] = await Promise.all([
      page.waitForRequest((r) => r.url().endsWith("/api/projects") && r.method() === "POST"),
      create.click(),
    ]);
    assert.equal(request.postDataJSON().repo_path, undefined);
    assert.equal(request.postDataJSON().repo, undefined);
    await button("Create your first task").click();
    const project = (await read("projects")).find((p) => p.name === "My prototype");
    assert.equal(path.dirname(project.repo_path), path.join(home, ".kamacu", "projects"));
    assert.ok(!existsSync(path.join(project.repo_path, ".git")));
    await page.getByPlaceholder("Task title").fill("Sketch the idea");
    await button("Create & Start").click();
    await page.getByText("Shared folder", { exact: true }).waitFor();
    await button("Agent actions").waitFor();
    const agentFolder = () => readFileSync(path.join(home, "agent-folder"), "utf8");
    for (let i = 0; i < 50 && agentFolder() !== project.repo_path; i++) await delay(100);
    assert.equal(agentFolder(), project.repo_path);
    assert.ok(await page.getByRole("tab", { name: "Diff" }).isDisabled());
    assert.ok(await button("New bash session").isEnabled());

    // A server restart should recover the original terminal even though the
    // task has no worktree and another task can use this same directory.
    const [sketch] = await read("projects/" + project.id + "/tasks");
    const sessionsURL = "sessions?task_id=" + sketch.id;
    const [before] = await read(sessionsURL);
    const sketchURL = page.url();
    await page.goto("about:blank");
    await stop("SIGKILL");
    await start();
    const [after] = await read(sessionsURL);
    assert.equal(after.id, before.id);
    assert.equal(after.status, "running");
    await page.goto(sketchURL);
    await button("Agent actions").waitFor();
    await button("Copy path to project folder").waitFor();
    assert.equal(await button("Create worktree").count(), 0);
    assert.deepEqual(errors, []);
    console.log(
      "First run, draft recovery, save only, mobile status changes, worktree retention, live agent recovery, prompt delivery and projects from scratch passed.",
    );
  } finally {
    await browser?.close();
    if (server && server.exitCode === null && server.signalCode === null) {
      const sessions = await fetch(base + "/api/sessions")
        .then((r) => r.json())
        .catch(() => []);
      for (const { id, status } of sessions) {
        if (status !== "running") continue;
        const url = base + "/api/sessions/" + id;
        await fetch(url + "/stop", { method: "POST" });
        for (let i = 0; i < 100; i++) {
          if ((await fetch(url).then((r) => r.json())).status === "exited") break;
          await delay(100);
        }
      }
    }
    await stop();
    endpoint.close();
    rmSync(home, { recursive: true, force: true });
  }
}
run().catch((error) => {
  console.error(error);
  process.exitCode = 1;
});
