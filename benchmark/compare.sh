#!/usr/bin/env bash
# Compare wall-clock time of:
#   1. system grep
#   2. qgrep local (single process, goroutines per chunk)
#   3. qgrep search (3 in-process workers, replicas=3, quorum=2)
#
# Usage:
#   ./benchmark/compare.sh                # generates a ~100 MB synthetic corpus
#   ./benchmark/compare.sh path/to/file   # use your own file
#   ITERATIONS=5 ./benchmark/compare.sh   # change run count (default 3)
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
QGREP="$ROOT_DIR/bin/qgrep"
PATTERN="${PATTERN:-error}"
ITERATIONS="${ITERATIONS:-3}"
WORKER_ADDRS=("127.0.0.1:7401" "127.0.0.1:7402" "127.0.0.1:7403")
JOINED_ADDRS="$(IFS=,; echo "${WORKER_ADDRS[*]}")"

if [[ ! -x "$QGREP" ]]; then
  echo "qgrep binary missing at $QGREP — run 'make build' first" >&2
  exit 1
fi

# 1. Decide on the input file: caller-provided or generated.
if [[ $# -ge 1 ]]; then
  FILE="$1"
  CLEANUP_FILE=""
else
  FILE="$(mktemp -t qgrep-bench.XXXX)"
  CLEANUP_FILE="$FILE"
  echo ">> generating ~100 MB synthetic corpus at $FILE"
  # ~100 MB: 1.5M lines averaging ~70 bytes each, every 11th line matches PATTERN.
  awk 'BEGIN {
    for (i = 1; i <= 1500000; i++) {
      if (i % 11 == 0)      print "error: failure number " i " on the bus"
      else if (i % 7 == 0)  print "warn: degraded path at line " i " — investigate"
      else                  print "ok " i ": request processed in " (i % 100) "ms — steady"
    }
  }' > "$FILE"
fi

SIZE_BYTES=$(stat -c %s "$FILE" 2>/dev/null || stat -f %z "$FILE")
SIZE_MB=$(( SIZE_BYTES / 1024 / 1024 ))
echo ">> input: $FILE (${SIZE_MB} MB), pattern: '$PATTERN', iterations: $ITERATIONS"

cleanup() {
  echo
  echo ">> stopping workers"
  for pid in "${WORKER_PIDS[@]:-}"; do
    [[ -n "${pid:-}" ]] && kill -INT "$pid" 2>/dev/null || true
  done
  wait 2>/dev/null || true
  [[ -n "$CLEANUP_FILE" ]] && rm -f "$CLEANUP_FILE"
}
trap cleanup EXIT

# 2. Start qgrep workers.
echo ">> starting ${#WORKER_ADDRS[@]} qgrep workers"
WORKER_PIDS=()
for addr in "${WORKER_ADDRS[@]}"; do
  "$QGREP" serve --listen "$addr" >/dev/null 2>&1 &
  WORKER_PIDS+=($!)
done
for addr in "${WORKER_ADDRS[@]}"; do
  for _ in $(seq 1 50); do
    if (echo > "/dev/tcp/${addr%:*}/${addr##*:}") 2>/dev/null; then
      break
    fi
    sleep 0.05
  done
done

# 3. Helper: run a command N times, print best/median wall-clock.
bench() {
  local label="$1"; shift
  local times=()
  for i in $(seq 1 "$ITERATIONS"); do
    local start end
    start=$(date +%s.%N)
    "$@" >/dev/null
    end=$(date +%s.%N)
    times+=("$(awk -v s="$start" -v e="$end" 'BEGIN { printf "%.3f", e - s }')")
  done
  local best
  best=$(printf '%s\n' "${times[@]}" | sort -n | head -1)
  printf "%-30s  best=%ss  runs=[%s]\n" "$label" "$best" "$(IFS=,; echo "${times[*]}")"
}

# 4. Run the three contenders.
echo
echo ">> results (lower is better)"

if command -v grep >/dev/null 2>&1; then
  bench "system grep" grep -c "$PATTERN" "$FILE"
else
  echo "(skipping system grep — not in PATH)"
fi

bench "qgrep local" "$QGREP" local -c "$PATTERN" "$FILE"

bench "qgrep search (3 workers)" \
  "$QGREP" search -c --workers "$JOINED_ADDRS" --replicas 3 "$PATTERN" "$FILE"

echo
echo ">> done. Numbers depend heavily on disk cache and CPU count."
echo ">> See benchmark/README.md for interpretation."
