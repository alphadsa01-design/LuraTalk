#!/usr/bin/env bash
set -euo pipefail

if [ "$#" -eq 0 ]; then
  echo "Usage: $0 /path/to/media-probe [probe flags]" >&2
  exit 2
fi

probe=$1
shift
shards=${SHARD_COUNT:-3}
size=${SHARD_SIZE:-500}
hold=${HOLD:-25s}
wait_seconds=${BARRIER_TIMEOUT:-240}
if ! [[ "$shards" =~ ^[1-9][0-9]*$ && "$size" =~ ^[1-9][0-9]*$ &&
        "$wait_seconds" =~ ^[1-9][0-9]*$ ]] || (( size % 2 != 0 )); then
  echo "Set positive SHARD_COUNT and BARRIER_TIMEOUT and an even SHARD_SIZE." >&2
  exit 2
fi

run_dir=$(mktemp -d "${TMPDIR:-/tmp}/airtalk-media-shards.XXXXXX")
echo "Shard logs: $run_dir"
pids=()

cleanup() {
  for pid in "${pids[@]:-}"; do
    if [ -n "$pid" ]; then kill "$pid" 2>/dev/null || true; fi
  done
  for pid in "${pids[@]:-}"; do
    if [ -n "$pid" ]; then wait "$pid" 2>/dev/null || true; fi
  done
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

wait_stage() {
  local shard=$1 stage=$2 deadline=$((SECONDS + wait_seconds))
  while [ ! -s "$run_dir/shard-$shard.$stage" ]; do
    if (( SECONDS >= deadline )) || ! kill -0 "${pids[$((shard - 1))]}" 2>/dev/null; then
      echo "Shard $shard did not reach $stage." >&2
      tail -15 "$run_dir/shard-$shard.log" >&2
      return 1
    fi
    sleep .1
  done
}

release() {
  local stage=$1
  echo $(( $(date +%s) + 2 )) > "$run_dir/$stage.tmp"
  mv "$run_dir/$stage.tmp" "$run_dir/$stage"
}

for ((i = 1; i <= shards; i++)); do
  "$probe" "$@" -count "$size" -hold "$hold" -barrier-dir "$run_dir" -shard-name "shard-$i" \
    > "$run_dir/shard-$i.log" 2>&1 &
  pids+=("$!")
  wait_stage "$i" matched
done

for ((i = 1; i <= shards; i++)); do
  wait_stage "$i" joined
done
echo "All $((shards * size)) participants joined LiveKit."
release publish

for ((i = 1; i <= shards; i++)); do
  wait_stage "$i" ready
done
echo "All $((shards * size)) participants are publishing. Starting the $hold common hold."
release measure

status=0
finish_deadline=$((SECONDS + wait_seconds))
for ((i = 1; i <= shards; i++)); do
  while kill -0 "${pids[$((i - 1))]}" 2>/dev/null; do
    if (( SECONDS >= finish_deadline )); then
      echo "Shard $i did not finish its media hold and cleanup." >&2
      tail -15 "$run_dir/shard-$i.log" >&2
      exit 1
    fi
    sleep .1
  done
  if ! wait "${pids[$((i - 1))]}"; then status=1; fi
  if ! grep 'RESULT ' "$run_dir/shard-$i.log"; then
    tail -15 "$run_dir/shard-$i.log" >&2
    status=1
  fi
done
pids=()
exit "$status"
