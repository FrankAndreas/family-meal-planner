#!/bin/bash
# Start the backend locally on port 8000 (Vite forwards /api there), with its database in backend/data. It runs in the
# Go dev container (scripts/go-dev.sh; nothing is installed on the host), published on 127.0.0.1 only: restart it after a
# change to the Go code. Ctrl-C stops it.
set -euo pipefail
root="$(cd "$(dirname "$0")/.." && pwd)"
cd "$root"
# Logins come from a family hub running locally (family-hub: scripts/dev-backend.sh, port 8086), reached from the
# container through the host
export HUB_URL="${HUB_URL:-http://host.docker.internal:8086}"
export DATA_DIR="${DATA_DIR:-./data}"    # in the container's working directory, backend/
mkdir -p backend/data
name=meal-planner-dev-backend
args="--init --name $name -p 127.0.0.1:8000:8000 --add-host host.docker.internal:host-gateway"
for var in HUB_URL HUB_PUBLIC_URL HUB_APP_KEY DATA_DIR DATABASE_URL TZ DEFAULT_LANGUAGE CORS_ORIGINS INBOUND_SECRET \
    INFOMANIAK_AI_TOKEN INFOMANIAK_AI_PRODUCT_ID AI_MODEL AI_CALLS_PER_HOUR AI_FAKE BRING_FAKE; do
    args+=" -e $var"
done
trap 'docker stop "$name" >/dev/null 2>&1 || true' EXIT INT TERM
GO_DEV_ARGS="$args" scripts/go-dev.sh go run ./cmd/meal-planner serve "$@"
