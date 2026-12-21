#!/usr/bin/env bash
# The frontend's types from the backend's API: writes frontend/openapi.json (the API as the backend describes it) and
# generates frontend/src/apiSchema.ts from it. Run after changing a schema or a route; until then a backend test and
# the frontend's lint fail. Go runs in its dev container (scripts/go-dev.sh), the generator in node:26: nothing is
# installed on the host.
set -euo pipefail
cd "$(dirname "$0")/.."
# Written to a temporary file first, so a failing build leaves the snapshot as it was
tmp="$(mktemp)"
trap 'rm -f "$tmp"' EXIT
scripts/go-dev.sh go run ./cmd/meal-planner openapi > "$tmp"
cat "$tmp" > frontend/openapi.json
docker run --rm --user "$(id -u):$(id -g)" -e HOME=/tmp -v "$PWD/frontend:/app" -w /app node:26 npm run --silent gen-types
