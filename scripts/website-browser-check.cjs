// Test the static site itself, independently of the Kamacu screenshot fixtures.
const assert = require("node:assert/strict");
const { pathToFileURL } = require("node:url");
const path = require("node:path");
const { chromium } = require(process.env.KAMACU_PLAYWRIGHT_PACKAGE || "playwright");
const site = process.argv[2] || pathToFileURL(path.resolve(__dirname, "../website/index.html")).href;

async function checkAccessibility(page) {
  if (!process.env.KAMACU_AXE_SCRIPT) return;
  const violations = await page.evaluate(async () => {
    const report = await window.axe.run();
    return report.violations.map(({ id, nodes }) => [id, nodes.map((node) => node.target)]);
  });
  assert.deepEqual(violations, []);
}

async function check(page, width) {
  await page.setViewportSize({ width, height: 840 });
  await page.goto(site);
  await page.evaluate(() => document.fonts.ready);
  assert.equal(await page.evaluate(() => document.documentElement.scrollWidth), width);
  await checkAccessibility(page);

  const nav = page.getByRole("navigation", { name: "Main" });
  assert.equal(await nav.getByRole("link", { name: "Assistant" }).getAttribute("href"), "#assistant");
  for (const link of await nav.getByRole("link").all()) {
    await link.click();
    const anchor = await link.getAttribute("href");
    await page.locator(anchor).waitFor();
    assert.equal(new URL(page.url()).hash, anchor);
  }
  await page.getByText("Take a tour", { exact: true }).click();
  for (const panel of await page.locator(".steps details").all()) {
    if (!(await panel.evaluate((el) => el.open))) await panel.locator("summary").click();
    assert.equal(await page.locator(".steps details[open]").count(), 1);
    await panel.locator("img").scrollIntoViewIfNeeded();
    await panel.locator("img").evaluate((img) => img.decode());
  }

  for (const demo of await page.locator(".demo").all()) {
    const button = demo.getByRole("button");
    const original = await button.textContent();
    await button.click();
    assert.ok(await demo.locator(".after").isVisible());
    assert.ok(await demo.locator(".before").isHidden());
    assert.notEqual(await button.textContent(), original);
    await button.click();
    assert.ok(await demo.locator(".before").isVisible());
    assert.ok(await demo.locator(".after").isHidden());
    assert.equal(await button.textContent(), original);
  }

  const dialog = page.locator("dialog[open]");
  const preview = dialog.locator("img");
  const matches = async (link) => {
    await preview.evaluate((img) => img.decode());
    assert.equal(await preview.getAttribute("src"), await link.evaluate((a) => a.href));
    assert.ok(await preview.getAttribute("alt"));
    assert.ok((await dialog.locator("span").textContent()).endsWith(await link.getAttribute("data-title")));
  };
  // Check alt text and keyboard focus for text links and both Android screenshots.
  for (const link of await page.locator("a.example, #assistant .shot").all()) {
    await link.press("Enter");
    await matches(link);
    await page.keyboard.press("Escape");
    await dialog.waitFor({ state: "hidden" });
    assert.ok(await link.evaluate((el) => el === document.activeElement));
  }

  const shots = await page.locator("a[data-title]").all();
  await shots[0].click();
  await page.keyboard.press("ArrowLeft");
  await matches(shots.at(-1));
  await page.keyboard.press("ArrowRight");
  for (const shot of shots) {
    await matches(shot);
    assert.ok(await dialog.locator(".viewport").evaluate((el) => el.scrollWidth <= el.clientWidth));
    await dialog.getByRole("button", { name: "Next screenshot" }).click();
  }
  await matches(shots[0]);
  await dialog.getByRole("button", { name: "Zoom" }).click();
  assert.ok(await dialog.locator(".viewport").evaluate((el) => el.scrollWidth > el.clientWidth));
  await checkAccessibility(page);
  await dialog.getByRole("button", { name: "Close screenshot" }).click();
  await dialog.waitFor({ state: "hidden" });
}

// Intercept both hosts so testing the real Pages file never needs a deployment.
async function checkPagesRedirect(browser, javaScriptEnabled) {
  const page = await browser.newPage({ javaScriptEnabled });
  const legacy = "https://jordeu.github.io/kamacu/";
  const destination = "https://kamacu.dev/";
  const suffix = "?from=docs&next=https%3A%2F%2Fexample.org#install";
  await page.route("**/*", (route) => {
    const url = new URL(route.request().url());
    if (url.origin + url.pathname === legacy) {
      return route.fulfill({ path: path.resolve(__dirname, "../pages/index.html") });
    }
    if (url.origin + url.pathname === destination) {
      return route.fulfill({ contentType: "text/html", body: '<main id="install">Kamacu</main>' });
    }
    return route.abort();
  });
  await page.goto(legacy + suffix, { waitUntil: "commit" });
  await page.waitForURL(destination + (javaScriptEnabled ? suffix : ""), { timeout: 5000 });
  await page.close();
}

async function run() {
  const browser = await chromium.launch({ executablePath: process.env.KAMACU_BROWSER_EXECUTABLE });
  try {
    await checkPagesRedirect(browser, true);
    await checkPagesRedirect(browser, false);
    const page = await browser.newPage({ reducedMotion: "reduce" });
    // Load axe before navigation so the production content policy stays enabled.
    if (process.env.KAMACU_AXE_SCRIPT) await page.addInitScript({ path: process.env.KAMACU_AXE_SCRIPT });
    page.setDefaultTimeout(5000);
    const errors = [];
    page.on("pageerror", (e) => errors.push(e.message));
    page.on("response", (response) => {
      if (response.status() >= 400) errors.push(response.url());
    });
    for (const width of [1440, 900, 390, 320]) await check(page, width);
    assert.deepEqual(errors, []);
    console.log("Website interaction checks passed");
  } finally {
    await browser.close();
  }
}

run().catch((error) => {
  console.error(error);
  process.exitCode = 1;
});
