import { defineConfig, devices } from '@playwright/test';
import path from 'node:path';
import { HUB_OUTBOX, PYTHON as python } from './tests/helpers';

// The tests start their own family hub (the hub's Docker image, HUB_IMAGE: logins and people, Admin PIN 1111), backend
// (fresh SQLite database) and frontend on ports of their own, so a dev server on 8000/5173 and its data are never
// touched. E2E_PYTHON: the Python with the backend's packages. HUB_IMAGE: the hub's image (default
// ghcr.io/frankandreas/family-hub/backend:latest; `docker pull` it for a newer hub). The backend is the Python one; the Go
// one instead with E2E_GO_BINARY (the path of a built meal-planner, as in CI) or E2E_GO_IMAGE (a backend-go image, built
// locally, run like the hub: no Go or libvips on the host).
export const BACKEND = 'http://localhost:8100';
export const FRONTEND = 'http://localhost:3100';
export const HUB = 'http://localhost:8130';
const database = path.resolve(__dirname, '.tmp', 'e2e.db');
const hubData = path.resolve(__dirname, '.tmp', 'hub');
const hubImage = process.env.HUB_IMAGE || 'ghcr.io/frankandreas/family-hub/backend:latest';
const hubContainer = 'meal-e2e-hub';
const hubEnv: Record<string, string> = {
    DATABASE_URL: `sqlite:///${hubData}/hub.db`,
    DATA_DIR: hubData,
    INITIAL_ADMIN_PIN: '1111',
    DEFAULT_LANGUAGE: 'en',
    // Plain http in the tests: a Secure cookie would never come back
    COOKIE_INSECURE: '1',
    // The hub's mails (confirming a person's address) go to a file the tests read, never sent
    RESEND_API_KEY: 'test',
    MAIL_FROM: 'hub@example.org',
    HUB_PUBLIC_URL: HUB,
    MAIL_OUTBOX: HUB_OUTBOX,
};
const hubCommand = `docker rm -f ${hubContainer} >/dev/null 2>&1; rm -rf "${hubData}" && mkdir -p "${hubData}" && exec docker run --rm `
    + `--name ${hubContainer} --network host --user "$(id -u):$(id -g)" -v "${hubData}:${hubData}" `
    + Object.keys(hubEnv).map(name => `-e ${name} `).join('') + `${hubImage} serve --port 8130`;

const backendEnv: Record<string, string> = {
    DATABASE_URL: `sqlite:///${database}`,
    DATA_DIR: path.dirname(database),
    HUB_URL: HUB,
    HUB_PUBLIC_URL: HUB,
    DEFAULT_LANGUAGE: 'en',
    // Recipe mails as the Cloudflare Email Worker delivers them, and a fake AI (never the real service)
    INBOUND_SECRET: 'e2e-inbound',
    AI_FAKE: '1',
    // A fake Bring! (never the real service): password "wrong" is refused, an item "FAIL" fails
    BRING_FAKE: '1',
    INFOMANIAK_AI_TOKEN: 'fake',
    INFOMANIAK_AI_PRODUCT_ID: 'fake',
};
const goBinary = process.env.E2E_GO_BINARY ? path.resolve(process.env.E2E_GO_BINARY) : '';
// The backend-go image sets this; a binary started here gets it too (libvips decodes only its safe formats)
if (goBinary) backendEnv.VIPS_BLOCK_UNTRUSTED = '1';
const goImage = process.env.E2E_GO_IMAGE;
const backendContainer = 'meal-e2e-backend';
const freshDatabase = `mkdir -p "${path.dirname(database)}" && rm -f "${database}"`;
const backendCommand = goBinary
    ? `${freshDatabase} && exec "${goBinary}" serve --port 8100`
    : goImage
        ? `docker rm -f ${backendContainer} >/dev/null 2>&1; ${freshDatabase} && exec docker run --rm --name ${backendContainer} `
            + `--network host --user "$(id -u):$(id -g)" -v "${path.dirname(database)}:${path.dirname(database)}" `
            + Object.keys(backendEnv).map(name => `-e ${name} `).join('') + `${goImage} serve --port 8100`
        : `${freshDatabase} && "${python}" -m uvicorn app.main:app --port 8100`;

export default defineConfig({
    testDir: './tests',
    // One backend and database for all tests; each test works with people of its own
    workers: 1,
    retries: process.env.CI ? 1 : 0,
    reporter: process.env.CI ? [['list'], ['html', { open: 'never' }]] : 'list',
    use: {
        baseURL: FRONTEND,
        // The tests find elements by their English texts (one test switches to German itself)
        locale: 'en-US',
        trace: 'retain-on-failure',
        screenshot: 'only-on-failure',
    },
    projects: [
        // The Friday planning happens on an iPad-sized screen in landscape
        { name: 'tablet', testIgnore: /(plan|shopping|ux)-phone\.spec\.ts/, use: { ...devices['Desktop Chrome'], viewport: { width: 1180, height: 820 }, hasTouch: true } },
        { name: 'phone', use: { ...devices['Pixel 7'] }, testMatch: /(axe|login|plan-phone|shopping-phone|ux-phone|use-up|swissmilk)\.spec\.ts/ },
    ],
    webServer: [
        {
            command: hubCommand,
            cwd: __dirname,
            url: `${HUB}/health`,
            env: hubEnv,
            gracefulShutdown: { signal: 'SIGTERM' as const, timeout: 10_000 },
            reuseExistingServer: false,
            timeout: 120_000,
        },
        {
            command: backendCommand,
            cwd: path.resolve(__dirname, '..', 'backend'),
            url: `${BACKEND}/health`,
            env: backendEnv,
            // docker run passes the stop to its container; a kill would leave the container running
            gracefulShutdown: { signal: 'SIGTERM' as const, timeout: 10_000 },
            reuseExistingServer: false,
            timeout: 60_000,
        },
        {
            // theme:copy as predev does: the page loads /theme-init.js first
            command: 'npm run theme:copy && npx vite --port 3100 --strictPort',
            cwd: path.resolve(__dirname, '..', 'frontend'),
            url: FRONTEND,
            // Vite forwards /api to the test backend, so the hub's cookie is the page's own (as with nginx)
            env: { API_PROXY: BACKEND },
            reuseExistingServer: false,
            timeout: 60_000,
        },
    ],
});
