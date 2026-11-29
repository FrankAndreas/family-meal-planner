import AxeBuilder from '@axe-core/playwright';
import { expect, test, type Page } from '@playwright/test';
import { call, createRecipe, login, newPerson, ownWeek, sendMail, uniqueName } from './helpers';

// Accessibility review 2026-11-08: axe finds nothing on any page, on the tablet and a phone (playwright.config.ts runs
// this file in both). Contrast on the glass cards axe can't measure: src/a11y.test.ts checks the colours
async function noViolations(page: Page, state: string) {
    const { violations } = await new AxeBuilder({ page })
        .withTags(['wcag2a', 'wcag2aa', 'wcag21a', 'wcag21aa', 'wcag22aa', 'best-practice'])
        .analyze();
    expect(violations.map(v => `${v.id}: ${v.nodes.map(n => n.target.join(' ')).join(', ')}`), state).toEqual([]);
}

// Every theme (light themes design 2026-11-29): only the person's theme in the answer the page sees is changed
for (const theme of ['aurora', 'light', 'pastel']) test(`no accessibility violations on any page (${theme})`, async ({ page, request }) => {
    test.setTimeout(120_000);
    await page.route('**/api/me', async route => {
        if (route.request().method() !== 'GET') return route.fallback();
        const response = await route.fetch();
        await route.fulfill({ response, json: { ...(await response.json()), theme } });
    });
    const parent = await newPerson(request);
    const recipe = await createRecipe(request, parent);
    const week = ownWeek();
    const errors = await login(page, parent.name);
    const start = (await call(request, parent, 'GET', `/plan?start=${week}`)).start;
    await call(request, parent, 'POST', '/plan/entries', { date: start, slot: 'dinner', recipe_id: recipe.id });
    const pages = [
        `/?woche=${week}`, '/rezepte', `/rezepte/${recipe.id}`, '/rezepte/neu', `/rezepte/${recipe.id}/bearbeiten`,
        '/woche-abschliessen', '/verlauf', '/einkaufsliste', '/posteingang', '/einstellungen',
    ];
    for (const path of pages) {
        await page.goto(path);
        // Loaded: the page's own title (a11y.spec.ts checks which) and its heading
        await expect(page).toHaveTitle(/ · Meal planner$/);
        await expect(page.getByRole('heading').first()).toBeVisible();
        await expect(page.locator('html')).toHaveAttribute('data-theme', theme);
        await noViolations(page, path);
    }
    expect(errors).toEqual([]);
});

// On a phone the week plan shows one day: its tabs are named by weekday and date, and the arrow keys move between them
test('the day tabs on a phone', async ({ page, request }, info) => {
    test.skip(info.project.name !== 'phone', 'the tablet shows the whole week');
    const parent = await newPerson(request);
    await login(page, parent.name);
    await page.goto(`/?woche=${ownWeek()}`);
    const saturday = page.getByRole('tab', { name: /^Saturday \d+\.\d+\.$/ });
    await saturday.click();
    await expect(saturday).toHaveAttribute('aria-selected', 'true');
    await page.keyboard.press('ArrowRight');
    const sunday = page.getByRole('tab', { name: /^Sunday / });
    await expect(sunday).toBeFocused();
    await expect(sunday).toHaveAttribute('aria-selected', 'true');
    await expect(saturday).toHaveAttribute('tabindex', '-1');
});

// A past week in the light themes: past days and a skipped dinner are told apart without fading the text below 4.5:1
for (const theme of ['light', 'pastel']) test(`a past week stays readable (${theme})`, async ({ page, request }, info) => {
    test.skip(info.project.name !== 'tablet');
    await page.route('**/api/me', async route => {
        if (route.request().method() !== 'GET') return route.fallback();
        const response = await route.fetch();
        await route.fulfill({ response, json: { ...(await response.json()), theme } });
    });
    const parent = await newPerson(request);
    const eaten = await createRecipe(request, parent);
    const skipped = await createRecipe(request, parent);
    const shift = (iso: string, days: number) => new Date(Date.parse(iso) + days * 86_400_000).toISOString().slice(0, 10);
    const past = shift((await call(request, parent, 'GET', '/plan')).start, -14);
    await call(request, parent, 'POST', '/plan/entries', { date: past, slot: 'dinner', recipe_id: eaten.id });
    const entry = await call(request, parent, 'POST', '/plan/entries', { date: shift(past, 1), slot: 'dinner', recipe_id: skipped.id });
    await call(request, parent, 'PATCH', `/plan/entries/${entry.id}`, { eaten: false });
    await login(page, parent.name);
    await page.goto(`/?woche=${past}`);
    await expect(page.getByText(skipped.title).first()).toBeVisible();
    await expect(page.locator('html')).toHaveAttribute('data-theme', theme);
    await noViolations(page, 'past week');
});

// Counts that only show with data: the inbox's waiting badge and a dinner planned for more people than the family
// (review 2026-11-29)
for (const theme of ['light', 'pastel']) test(`the inbox badge and a people count (${theme})`, async ({ page, request }, info) => {
    test.skip(info.project.name !== 'tablet');
    await page.route('**/api/me', async route => {
        if (route.request().method() !== 'GET') return route.fallback();
        const response = await route.fetch();
        await route.fulfill({ response, json: { ...(await response.json()), theme } });
    });
    const address = `${uniqueName('p')}@example.ch`;
    const parent = await newPerson(request, 'PARENT', address);
    await sendMail(request, address, uniqueName('Kuchen '));
    const recipe = await createRecipe(request, parent);
    const week = ownWeek();
    const start = (await call(request, parent, 'GET', `/plan?start=${week}`)).start;
    await call(request, parent, 'POST', '/plan/entries', { date: start, slot: 'dinner', recipe_id: recipe.id, people: 9 });
    await login(page, parent.name);
    await page.goto(`/?woche=${week}`);
    await expect(page.locator('html')).toHaveAttribute('data-theme', theme);
    await expect(page.getByText(recipe.title).first()).toBeVisible();
    await expect(page.getByRole('navigation').getByText(/^\d+$/).first()).toBeVisible();
    await noViolations(page, 'badge and people');
});
