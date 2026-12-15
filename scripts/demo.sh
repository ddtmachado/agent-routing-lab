#!/usr/bin/env bash
set -euo pipefail

root="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd)"
cd -- "$root"

smoke=false
config="configs/offline.yaml"
while (($#)); do
    case "$1" in
        --smoke) smoke=true; shift ;;
        --config)
            if (($# < 2)) || [[ -z "$2" ]]; then
                echo "--config requires a path" >&2
                exit 1
            fi
            config="$2"
            shift 2
            ;;
        *)
            echo "Usage: $0 [--smoke] [--config PATH]" >&2
            exit 1
            ;;
    esac
done

if "$smoke"; then
    if [[ "${LAB_ROUTING_BACKEND:-mock}" != "mock" || "$config" != "configs/offline.yaml" ]]; then
        echo "--smoke requires the offline profile and mock backend; no paid calls are made" >&2
        exit 1
    fi
    export LAB_ROUTING_BACKEND=mock
fi

for tool in go curl python3; do
    if ! command -v "$tool" >/dev/null 2>&1; then
        echo "Required tool not found: $tool" >&2
        exit 1
    fi
done

pids=()
cleanup() {
    local pid
    for pid in "${pids[@]}"; do
        if kill -0 "$pid" 2>/dev/null; then
            if ! kill -TERM "$pid" 2>/dev/null && kill -0 "$pid" 2>/dev/null; then
                echo "Failed to terminate child process $pid" >&2
            fi
        fi
    done
    # Reap only our children, allowing a bounded graceful shutdown first.
    for ((attempt = 0; attempt < 50; attempt++)); do
        local running=false
        for pid in "${pids[@]}"; do
            if kill -0 "$pid" 2>/dev/null; then running=true; fi
        done
        if ! "$running"; then break; fi
        sleep 0.1
    done
    for pid in "${pids[@]}"; do
        if kill -0 "$pid" 2>/dev/null; then
            if ! kill -KILL "$pid" 2>/dev/null && kill -0 "$pid" 2>/dev/null; then
                echo "Failed to kill child process $pid" >&2
            fi
        fi
        wait "$pid" 2>/dev/null || true
    done
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

mkdir -p bin logs
go build -o bin/orchestrator ./cmd/orchestrator
go build -o bin/sample-agent ./cmd/sample-agent

# Do not mistake unrelated listeners for our own services.
python3 - <<'PY'
import socket

sockets = []
try:
    for port in (8080, 8081, 8082, 8083, 9081):
        listener = socket.socket()
        sockets.append(listener)
        listener.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
        listener.bind(("127.0.0.1", port))
finally:
    for listener in sockets:
        listener.close()
PY

start_process() {
    local name="$1"
    shift
    "$@" >"logs/$name.out.log" 2>"logs/$name.err.log" &
    pids+=("$!")
}

check_children() {
    local pid
    for pid in "${pids[@]}"; do
        if ! kill -0 "$pid" 2>/dev/null; then
            echo "Child process exited; inspect logs" >&2
            return 1
        fi
    done
}

wait_endpoint() {
    local url="$1"
    local status
    for ((attempt = 0; attempt < 100; attempt++)); do
        check_children
        if status="$(curl --silent --output /dev/null --write-out '%{http_code}' --max-time 1 --noproxy '*' "$url")" &&
            [[ "$status" == 200 || "$status" == 204 ]]; then
            check_children
            return
        fi
        sleep 0.1
    done
    echo "Endpoint did not become ready: $url" >&2
    return 1
}

start_process go ./bin/sample-agent -role go -http 127.0.0.1:8081 -grpc 127.0.0.1:9081
start_process architecture ./bin/sample-agent -role architecture -http 127.0.0.1:8082
start_process general ./bin/sample-agent -role general -http 127.0.0.1:8083
for port in 8081 8082 8083; do
    wait_endpoint "http://127.0.0.1:$port/.well-known/agent-card.json"
done
start_process orchestrator ./bin/orchestrator -config "$config"
wait_endpoint http://127.0.0.1:8080/healthz

if "$smoke"; then
    python3 - <<'PY'
import json
import urllib.request

opener = urllib.request.build_opener(urllib.request.ProxyHandler({}))
cases = (
    ("Go error handling", "go", "GRPC", ""),
    ("Explain architecture", "architecture", "JSONRPC", ""),
    ("Tell me a recipe", "general", "JSONRPC", "out_of_scope"),
    ("ambiguous Go request", "general", "JSONRPC", "low_confidence"),
)
for message, agent, transport, reason in cases:
    request = urllib.request.Request(
        "http://127.0.0.1:8080/v1/messages",
        data=json.dumps({"message": message}).encode(),
        headers={"Content-Type": "application/json"},
    )
    with opener.open(request, timeout=20) as response:
        result = json.load(response)
    if (
        result["agent_id"] != agent
        or result["transport"] != transport
        or result["routing"].get("fallback_reason", "") != reason
        or result["routing"]["backend"] != "mock"
        or not result["answer"].startswith("Curated")
    ):
        raise SystemExit(f"Unexpected smoke response: {result}")
    print(f"PASS agent={agent} transport={transport} fallback={reason}")
PY
    check_children
else
    echo "Four processes ready at http://127.0.0.1:8080. Ctrl+C stops them; logs are in ./logs."
    while true; do
        check_children
        sleep 1
    done
fi
