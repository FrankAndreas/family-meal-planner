#!/usr/bin/env bash
# The memory both backends use, measured the same way: each in its runtime image, on fresh data, at rest and after the most
# work the backend does: a recipe mail of 25 MiB (read and imported), a scan of 10 pictures, a 48 MP HEIC photo of about
# 20 MB, each in a backend of its own (a fresh container), so the memory after it is that one's. For each: the most memory while it ran, right after, and 30 s later. From /proc/<pid>/status of the container's one
# process; swap counts, so a process pushed out to swap doesn't look small; "its own" leaves out mapped files (shared
# libraries such as libvips), which the kernel drops and reads again rather than swapping.
#   scripts/measure-memory.sh
# PYTHON: the Python with Pillow and pillow-heif that makes the pictures (default venv/bin/python); PYTHON_IMAGE, GO_IMAGE: images
# of backend/ and backend-go/ to use instead of building them; HUB_IMAGE: the hub's image (default
# ghcr.io/frankandreas/family-hub/backend:latest). The Go backend runs with GOMEMLIMIT=64MiB.
# The containers are in a network of their own that leads nowhere; they, it, the images built here and the pictures
# (invented) are removed at the end. The AI is the fake (AI_FAKE=1): nothing is asked of another server.
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
python="$(realpath -s "${PYTHON:-$root/venv/bin/python}")"
hub_image="${HUB_IMAGE:-ghcr.io/frankandreas/family-hub/backend:latest}"
net="meal-memory-$$"
built=()
tmp="$(mktemp -d)"
state="$tmp/state"
mkdir -p "$state" "$tmp/hub"
cleanup() {
    docker rm -f "$net-hub" "$net-backend" >/dev/null 2>&1 || true
    docker network rm "$net" >/dev/null 2>&1 || true
    if [ ${#built[@]} -gt 0 ]; then docker rmi "${built[@]}" >/dev/null 2>&1 || true; fi
    rm -rf "$tmp"
}
trap cleanup EXIT
trap 'exit 130' INT TERM

if [ -z "${PYTHON_IMAGE:-}" ]; then
    PYTHON_IMAGE="meal-planner-backend:$net"
    built+=("$PYTHON_IMAGE")
    docker build -q -t "$PYTHON_IMAGE" "$root/backend" >/dev/null
fi
if [ -z "${GO_IMAGE:-}" ]; then
    GO_IMAGE="meal-planner-backend-go:$net"
    built+=("$GO_IMAGE")
    docker build -q -t "$GO_IMAGE" "$root/backend-go" >/dev/null
fi
docker network create --internal "$net" >/dev/null
user="$(id -u):$(id -g)"
address() { docker inspect -f '{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}' "$1"; }
wait_for() {
    local _
    for _ in $(seq 1 240); do
        if curl -fsS -o /dev/null --noproxy '*' "$1" 2>/dev/null; then return 0; fi
        sleep 0.5
    done
    echo "no answer: $1" >&2
    return 1
}

docker run -d --name "$net-hub" --network "$net" --user "$user" -v "$tmp/hub:$tmp/hub" -v "$state:$state" \
    -e DATABASE_URL="sqlite:///$tmp/hub/hub.db" -e DATA_DIR="$tmp/hub" -e INITIAL_ADMIN_PIN=1111 -e DEFAULT_LANGUAGE=en -e COOKIE_INSECURE=1 \
    -e RESEND_API_KEY=test -e MAIL_FROM=hub@example.org -e HUB_PUBLIC_URL=https://home.local.example.org -e MAIL_OUTBOX="$state/outbox.jsonl" \
    "$hub_image" serve --port 8000 >/dev/null
hub="http://$(address "$net-hub"):8000"
wait_for "$hub/health"
"$python" "$root/scripts/contract_session.py" hub --state "$state" --hub "$hub"

measure() {  # <title> <image> <step> <option>...: a fresh backend for one step, so what it holds is that step's own
    local title="$1" image="$2" step="$3" backend pid
    shift 3
    mkdir "$tmp/data"
    docker run -d --name "$net-backend" --network "$net" --user "$user" -v "$tmp/data:/app/data" \
        -e DATABASE_URL=sqlite:///./data/meals.db -e DATA_DIR=./data -e HUB_URL="$hub" -e HUB_PUBLIC_URL=https://home.local.example.org \
        -e HUB_APP_KEY=meals -e DEFAULT_LANGUAGE=en -e TZ=Europe/Zurich -e INBOUND_SECRET=contract-inbound-secret -e AI_FAKE=1 -e BRING_FAKE=1 \
        -e INFOMANIAK_AI_TOKEN=fake -e INFOMANIAK_AI_PRODUCT_ID=fake "$@" "$image" >/dev/null
    backend="http://$(address "$net-backend"):8000"
    wait_for "$backend/health"
    pid="$(docker inspect -f '{{.State.Pid}}' "$net-backend")"
    "$python" "$root/scripts/contract_session.py" load --state "$state" --hub "$hub" --target "$backend" --pid "$pid" --label "$title, only $step" --only "$step"
    docker rm -f "$net-backend" >/dev/null
    rm -rf "$tmp/data"
}

for step in mail scan photo; do
    measure "Python" "$PYTHON_IMAGE" "$step"
done
# GOMEMLIMIT as compose sets it
for step in mail scan photo; do
    measure "Go, GOMEMLIMIT=64MiB" "$GO_IMAGE" "$step" -e GOMEMLIMIT=64MiB
done
