// Run against Vite preview with API fixtures. Pass the server URL as the first argument.
const { chromium } = require(process.env.KAMACU_PLAYWRIGHT_PACKAGE || 'playwright');
const assert = require('node:assert/strict');

(async () => {
  const browser = await chromium.launch({ executablePath: process.env.KAMACU_BROWSER_EXECUTABLE });
  try {
    const page = await browser.newPage({ viewport: { width: 1200, height: 800 } });
    page.setDefaultTimeout(5000);
    const now = Date.parse('2026-12-18T12:00:00Z');
    await page.clock.install();
    await page.clock.setFixedTime(new Date(now));
    const tasks = [1, 7, 30, 31].map(days => ({
      id: days, project_id: 1, title: `Finished ${days} ${days === 1 ? "day" : "days"} ago`, description: '',
      position: days, status: 'done', source: 'manual', branch: `task/day-${days}`,
      done_at: new Date(now - days * 86_400_000).toISOString(),
      updated_at: new Date(now).toISOString(),
    }));
    tasks.push({ ...tasks[3], id: 32, title: 'Reopened', status: 'todo', branch: null });
    await page.route('**/api/**', route => {
      const path = new URL(route.request().url()).pathname;
      const data = {
        '/api/projects': [{ id: 1, name: 'Board', workspace_id: 1, icon_letters: 'B' }],
        '/api/workspaces': [{ id: 1, name: 'Work' }],
        '/api/projects/1/tasks': tasks,
        '/api/tasks/31': tasks[3],
        '/api/settings': { github_integration: { value: 'off' } },
      };
      return route.fulfill({ json: data[path] ?? [] });
    });

    await page.goto(process.argv[2] + '/projects/1');
    const filter = page.getByRole('combobox', { name: 'Filter Done by completion date' });
    async function checkBoard(label, days) {
      await filter.waitFor();
      assert.equal(await filter.innerText(), label);
      assert.deepEqual(await page.getByRole('article').evaluateAll(cards =>
        cards.map(card => card.getAttribute('aria-label'))),
        [32, ...days].map(id => `Task #${id}`));
    }
    await checkBoard('Last week', [1, 7]);
    await filter.click();
    await page.getByRole('option', { name: 'Last 24h' }).click();
    await checkBoard('Last 24h', [1]);
    await filter.click();
    await page.getByRole('option', { name: 'Last month' }).click();
    await checkBoard('Last month', [1, 7, 30]);

    await page.clock.setFixedTime(new Date(now + 60_000));
    await page.clock.fastForward(60_000);
    await page.getByRole('article', { name: 'Task #30' }).waitFor({ state: 'detached' });
    await checkBoard('Last month', [1, 7]);

    const search = page.getByRole('searchbox', { name: /Search tasks/ });
    const old = page.getByRole('button', { name: tasks[3].title });
    for (const query of ['Finished 31', 'day-31', '#31']) {
      await search.fill(query);
      await old.waitFor();
      await page.getByRole('button', { name: 'Clear filters' }).click();
      await checkBoard('Last month', [1, 7]);
    }
    await search.fill('#31');
    await old.click();
    await page.waitForURL('**/projects/1/tasks/31');
    console.log('Done ranges and historical task search passed');
  } finally {
    await browser.close();
  }
})();
