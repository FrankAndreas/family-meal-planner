# Browser tests

Playwright starts its own family hub (port 8130, from its Docker image `HUB_IMAGE`, default
`ghcr.io/frankandreas/family-hub/backend:latest`; Admin PIN `1111`), backend (port 8100, fresh SQLite database in `e2e/.tmp`, `DEFAULT_LANGUAGE=en`) and frontend (port 3100), so
dev servers and their data are never touched. `docker pull` the image for a newer hub.

```bash
cd e2e
npm install
npx playwright install chromium
docker build -t meal-planner-backend:e2e ../backend
E2E_GO_IMAGE=meal-planner-backend:e2e npm test
```

The backend runs from its image (`E2E_GO_IMAGE`, nothing to install), or from a built binary (`E2E_GO_BINARY`, as in
CI). Build the image again after a change to the backend. Projects: `tablet` (1180×820,
the iPad used for planning) runs everything; `phone` runs the login tests.
