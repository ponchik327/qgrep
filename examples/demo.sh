#!/usr/bin/env bash
# Demo: spin up 3 local workers and run a distributed search against them.
# Run via `make demo` from the repository root.
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
QGREP="$ROOT_DIR/bin/qgrep"
SAMPLE="$ROOT_DIR/examples/sample-data/lorem.txt"
WORKER_ADDRS=("127.0.0.1:7301" "127.0.0.1:7302" "127.0.0.1:7303")
LOG_DIR="$(mktemp -d)"
PIDS=()

if [[ ! -x "$QGREP" ]]; then
  echo "qgrep binary missing at $QGREP — run 'make build' first" >&2
  exit 1
fi

cleanup() {
  echo
  echo ">> stopping workers"
  for pid in "${PIDS[@]}"; do
    kill -INT "$pid" 2>/dev/null || true
  done
  wait 2>/dev/null || true
  rm -rf "$LOG_DIR"
}
trap cleanup EXIT

echo ">> starting ${#WORKER_ADDRS[@]} workers (logs in $LOG_DIR)"
for addr in "${WORKER_ADDRS[@]}"; do
  "$QGREP" serve --listen "$addr" >"$LOG_DIR/$addr.log" 2>&1 &
  PIDS+=($!)
done

# Wait until every worker is accepting connections.
for addr in "${WORKER_ADDRS[@]}"; do
  for _ in $(seq 1 50); do
    if (echo > "/dev/tcp/${addr%:*}/${addr##*:}") 2>/dev/null; then
      break
    fi
    sleep 0.05
  done
done

joined="$(IFS=,; echo "${WORKER_ADDRS[*]}")"

echo
echo ">> qgrep search -i -n error --workers $joined --replicas 3"
"$QGREP" search -i -n --workers "$joined" --replicas 3 error "$SAMPLE"

echo
echo ">> qgrep search -c -v -E '^ok' --workers $joined (lines that aren't ok)"
"$QGREP" search -c -v -E --workers "$joined" --replicas 3 '^ok' "$SAMPLE"
