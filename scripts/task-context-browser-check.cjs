// Run with KAMACU_BROWSER_TEST=1 go test ./internal/api -run '^TestTaskContextBrowser$'
const { chromium } = require(process.env.KAMACU_PLAYWRIGHT_PACKAGE || "playwright");
const assert = require("node:assert/strict");

(async () => {
  const browser = await chromium.launch({
    executablePath: process.env.KAMACU_BROWSER_EXECUTABLE,
    args: ["--no-sandbox"],
  });
  try {
    const page = await browser.newPage();
    page.setDefaultTimeout(5000);
    const errors = [];
    page.on("pageerror", error => errors.push(error.message));
    let fail = false, lists = 0, previews = 0;
    await page.route("**/api/**", route => {
      const path = new URL(route.request().url()).pathname;
      if (path.endsWith("/context")) {
        lists++;
        if (fail) return route.fulfill({ status: 503, json: { error: "Offline" } });
        return route.continue();
      }
      if (path.includes("/context/")) {
        previews++;
        return route.continue();
      }
      if (/^\/api\/(projects|workspaces|tasks\/\d+)$/.test(path)) return route.continue();
      return route.fulfill({ json: path === "/api/settings" ? {} : [] });
    });
    await page.goto(process.argv[2]);
    const tab = page.getByRole("tab", { name: "Context" });
    await tab.waitFor();
    assert.equal(lists, 0);
    assert.ok(await page.getByRole("tab", { name: "Diff" }).isDisabled());
    await tab.click();
    const skill = page.getByRole("button", { name: /Example skill/ });
    await skill.waitFor();
    assert.equal(previews, 0);
    await skill.click();
    await page.getByText("Unique preview content", { exact: false }).waitFor();
    assert.equal(previews, 1);
    await page.setViewportSize({ width: 390, height: 844 });
    await page.getByRole("searchbox", { name: "Filter skills" }).fill("no matches");
    await page.getByText("No matching skills.").waitFor();
    const memories = await page.getByRole("button", { name: /memory\// }).allTextContents();
    assert.match(memories[0], /global.md/);
    assert.match(memories[1], /project.md/);
    const refresh = page.getByRole("button", { name: "Refresh" });
    fail = true;
    await refresh.click();
    await page.getByText(/Couldn’t load context/).waitFor();
    assert.equal(await page.getByText("General preferences").count(), 0);
    fail = false;
    await refresh.click();
    await page.getByText("General preferences").waitFor();
    assert.deepEqual(errors, []);
  } finally {
    await browser.close();
  }
})();
