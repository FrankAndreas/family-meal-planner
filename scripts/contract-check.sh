#!/usr/bin/env bash
# The contract check of the Go backend: starts a family hub (the hub's image, as the browser tests do), a stand-in for the
# internet (recipe sites, Swissmilk, Bring!, the AI's service, Cloudflare Access's keys), the Python backend and the Go backend
# (both in their runtime images) on fresh data, runs the same API session against both and compares the answers
# (scripts/contract_session.py says how and what not), then the databases and files and what each asked of other servers.
# Then it swaps the folders: each backend goes on with the other's data, everything is read again and must be, to the byte,
# what the data's author answered, and the same changes are made to both. Then Bring! and the AI as they are in production
# (not the fakes), a backend with no mail secret and no AI, and last a hub that is gone.
#   scripts/contract-check.sh
# PYTHON: the Python with Pillow and pillow-heif (default venv/bin/python); PYTHON_IMAGE, GO_IMAGE: images of backend/ and
# backend-go/ to use instead of building them; HUB_IMAGE: the hub's image (default ghcr.io/frankandreas/family-hub/backend:latest);
# KEEP: a folder to keep the logs in.
#
# Nothing leaves this machine: all containers are in a network that leads nowhere (docker --internal) with an address range
# of its own, so that a stand-in can have an address the backends take for a public one (they refuse private ones). The
# names of the stand-ins lead to it, names of the home network and of IPv6 forms to the addresses a backend must refuse.
# Everything is in a temporary folder, removed at the end with the containers, the network and the images built here:
# backend/data is never touched.
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
python="$(realpath -s "${PYTHON:-$root/venv/bin/python}")"
hub_image="${HUB_IMAGE:-ghcr.io/frankandreas/family-hub/backend:latest}"
net="meal-contract-$$"
internet_ip=203.0.114.10 hub_ip=203.0.114.20 py_ip=203.0.114.30 go_ip=203.0.114.31
hub="http://$hub_ip:8000" py="http://$py_ip:8000" go="http://$go_ip:8000"
built=()
tmp="$(mktemp -d)"
state="$tmp/state"
mkdir -p "$state" "$tmp/hub"

cleanup() {
    if [ -n "${KEEP:-}" ]; then
        mkdir -p "$KEEP"
        for c in internet hub python go; do docker logs "$net-$c" >"$KEEP/last-$c.log" 2>&1 || true; done
    fi
    docker rm -f "$net-internet" "$net-hub" "$net-python" "$net-go" >/dev/null 2>&1 || true
    docker network rm "$net" >/dev/null 2>&1 || true
    if [ ${#built[@]} -gt 0 ]; then docker rmi "${built[@]}" >/dev/null 2>&1 || true; fi
    if [ -n "${KEEP:-}" ]; then mkdir -p "$KEEP" && cp "$tmp"/*.log "$KEEP" 2>/dev/null || true; fi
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

docker network create --internal --subnet 203.0.114.0/24 --gateway 203.0.114.1 "$net" >/dev/null
user="$(id -u):$(id -g)"
secret=contract-inbound-secret
audience="$(printf 'a%.0s' {1..64})"

tail_logs() {
    local c
    for c in internet hub python go; do echo "-- $c" >&2; docker logs --tail 60 "$net-$c" >&2 2>&1 || true; done
}
answers() { curl -fsS -o /dev/null --noproxy '*' "$@" 2>/dev/null; }
wait_for() {
    local _
    for _ in $(seq 1 240); do
        if answers "$1"; then return 0; fi
        sleep 0.5
    done
    echo "no answer: $1" >&2
    tail_logs
    return 1
}

# A certificate for every name the stand-in has, which the backends and the hub trust (SSL_CERT_FILE)
openssl req -x509 -newkey rsa:2048 -nodes -keyout "$state/tls-key.pem" -out "$state/ca.pem" -days 2 -subj "/CN=contract check" \
    -addext "subjectAltName=DNS:team.example.org,DNS:www.swissmilk.ch,DNS:api.swissmilk.ch,DNS:recipes.example.org,DNS:api.getbring.com,DNS:api.infomaniak.com" \
    -addext "basicConstraints=critical,CA:TRUE" -addext "keyUsage=critical,digitalSignature,keyCertSign" 2>/dev/null
"$python" "$root/scripts/contract_session.py" access --state "$state"

docker run -d --name "$net-internet" --network "$net" --ip "$internet_ip" --user "$user" --sysctl net.ipv4.ip_unprivileged_port_start=0 \
    -v "$state:$state" -v "$root/scripts:/scripts:ro" -v "$root/tests/pages:/tests/pages:ro" \
    "$PYTHON_IMAGE" python -I /scripts/contract_session.py internet --state "$state" >/dev/null
# The hub as in e2e/playwright.config.ts (Admin PIN 1111, mails to a file, plain http cookies); for visitors from outside it
# checks Cloudflare Access's tokens as always, with the keys of the stand-in
docker run -d --name "$net-hub" --network "$net" --ip "$hub_ip" --user "$user" -v "$tmp/hub:$tmp/hub" -v "$state:$state" \
    --add-host "team.example.org:$internet_ip" \
    -e DATABASE_URL="sqlite:///$tmp/hub/hub.db" -e DATA_DIR="$tmp/hub" -e INITIAL_ADMIN_PIN=1111 -e DEFAULT_LANGUAGE=en -e COOKIE_INSECURE=1 \
    -e RESEND_API_KEY=test -e MAIL_FROM=hub@example.org -e HUB_PUBLIC_URL=https://home.local.example.org -e MAIL_OUTBOX="$state/outbox.jsonl" \
    -e CF_TEAM_DOMAIN=team.example.org -e CF_AUDIENCE="$audience" -e SSL_CERT_FILE="$state/ca.pem" \
    "$hub_image" serve --port 8000 >/dev/null
wait_for "$hub/health"

# Both backends with the same settings: start_backends <Python's data folder> <Go's> <setting>...
start_backends() {
    python_data="$1" go_data="$2"
    shift 2
    mkdir -p "$python_data" "$go_data"
    local settings=(DATABASE_URL=sqlite:///./data/meals.db DATA_DIR=./data HUB_URL="$hub" HUB_PUBLIC_URL=https://home.local.example.org
        HUB_APP_KEY=meals DEFAULT_LANGUAGE=en TZ=Europe/Zurich SSL_CERT_FILE="$state/ca.pem" "$@")
    local setting options=()
    for setting in "${settings[@]}"; do options+=(-e "$setting"); done
    local hosts=()
    for name in recipes.example.org www.swissmilk.ch api.swissmilk.ch api.getbring.com api.infomaniak.com; do hosts+=(--add-host "$name:$internet_ip"); done
    # Names that lead to what a backend must refuse: the home network, and IPv6 forms of it
    hosts+=(--add-host intern.example.org=192.168.1.9 --add-host v6.example.org=fd00::5 --add-host nat64.example.org=64:ff9b::a00:5
        --add-host mapped.example.org=::ffff:10.0.0.5)
    docker run -d --name "$net-python" --network "$net" --ip "$py_ip" --user "$user" -v "$python_data:/app/data" -v "$state:$state:ro" \
        "${hosts[@]}" "${options[@]}" "$PYTHON_IMAGE" >/dev/null
    # GOMEMLIMIT as in compose (if it sets it): not set here
    docker run -d --name "$net-go" --network "$net" --ip "$go_ip" --user "$user" -v "$go_data:/app/data" -v "$state:$state:ro" \
        "${hosts[@]}" "${options[@]}" "$GO_IMAGE" serve --port 8000 >/dev/null
    wait_for "$py/health"
    wait_for "$go/health"
}

stop_backends() {
    docker stop "$net-python" "$net-go" >/dev/null
    docker logs "$net-python" >>"$tmp/python.log" 2>&1
    docker logs "$net-go" >>"$tmp/go.log" 2>&1
    docker rm "$net-python" "$net-go" >/dev/null
}

status=0
# ONLY: the modes to run, e.g. "session wire" (the swapped one needs the session before it)
wanted() { [ -z "${ONLY:-}" ] || [[ " $ONLY " == *" $1 "* ]]; }
session() {  # one mode; differences are kept for the end, anything else ends the check
    local code=0
    "$python" "$root/scripts/contract_session.py" "$1" --state "$state" --hub "$hub" --python "$py" --go "$go" \
        --python-data "$python_data" --go-data "$go_data" --python-ip "$py_ip" --go-ip "$go_ip" || code=$?
    case "$code" in
        0) ;;
        3) status=1 ;;
        *) tail_logs; exit 1 ;;
    esac
}

family=(INBOUND_SECRET="$secret" AI_FAKE=1 BRING_FAKE=1 INFOMANIAK_AI_TOKEN=fake INFOMANIAK_AI_PRODUCT_ID=fake)

if wanted session; then
    echo "== The same session against both"
    start_backends "$tmp/data-python" "$tmp/data-go" "${family[@]}"
    session session
    stop_backends
fi

if wanted swapped; then
    echo "== Swapped: Python on Go's data, Go on Python's"
    start_backends "$tmp/data-go" "$tmp/data-python" "${family[@]}"
    session swapped
    stop_backends
fi

if wanted wire; then
    echo "== Bring! and the AI as in production, against the stand-in"
    start_backends "$tmp/wire-python" "$tmp/wire-go" INBOUND_SECRET="$secret" INFOMANIAK_AI_TOKEN=fake INFOMANIAK_AI_PRODUCT_ID=fake
    session wire
    stop_backends
fi

if wanted bare; then
    echo "== Without a mail secret and without an AI"
    start_backends "$tmp/bare-python" "$tmp/bare-go" BRING_FAKE=1
    session bare
    stop_backends
fi

if wanted no-hub; then
    echo "== Without a hub"
    start_backends "$tmp/bare-python" "$tmp/bare-go" "${family[@]}"
    # A login the backends know a moment ago, then the hub is gone
    "$python" "$root/scripts/contract_session.py" warm --state "$state" --python "$py" --go "$go"
    docker stop "$net-hub" >/dev/null
    session no-hub
    stop_backends
fi

echo "== What went out, and the logs"
"$python" - "$state" "$tmp/python.log" "$tmp/go.log" "$secret" <<'PY' || status=1
import json, re, sys
state, python_log, go_log, secret = sys.argv[1:]
tokens = json.load(open(f"{state}/readings.json"))["tokens"]
secrets = [secret, "fake", *(t for t in tokens.values() if len(t) > 12)]
found = 0
for path in (python_log, go_log):
    lines = open(path, errors="replace").read().splitlines()
    for line in lines:
        # "fake" is also a word of the app's own wording
        if any(len(s) > 12 and s in line for s in secrets) or re.search(r"[\w.]+@example\.org|\b2468\b|Bearer [\w.-]{12,}", line):
            print(f"A SECRET IN {path.rsplit('/', 1)[-1]}: {line[:200]}")
            found += 1
    print(f"{path.rsplit('/', 1)[-1]}: {len(lines)} lines")
sys.exit(bool(found))
PY
echo "The Go backend's warnings and errors (each once):"
grep -E ' (WARN|ERROR) |level=(WARN|ERROR)' "$tmp/go.log" | sed -E 's/^[0-9/ T:.+-]+//; s/^time=[^ ]+ //' | sort | uniq -c | sed 's/^/  /' | cut -c1-220 || true
echo "Python's warnings and errors (each once):"
grep -E ' (WARNING|ERROR) ' "$tmp/python.log" | sed -E 's/^[0-9/ T:.,-]+//' | sort | uniq -c | sed 's/^/  /' | cut -c1-220 || true

if [ "$status" = 0 ]; then echo "contract ok"; else echo "contract check failed" >&2; fi
exit "$status"
