# tests/lib/parallel.sh — sourced: runs independent tests side by side. Most of a suite's time is
# spent waiting, not computing, so more of them run at once than the machine has cores.

# parallel <jobs> <command> <arg>... — '<command> <arg>' for every arg, at most <jobs> at a time, each
# in a subshell. Prints each one's output whole, in the order of the args; fails when any failed or
# did not finish. Ended by a TERM (a suite's time limit), it prints what the unfinished ones said.
parallel() {
  local jobs=$1 cmd=$2 out i next=0 rc=0
  shift 2
  local -a args=("$@") pids=()
  out=$(mktemp -d) || return 2
  trap 'for ((; next < ${#args[@]}; next++)); do
          cat "$out/$next" 2>/dev/null; [ -e "$out/$next.ok" ] || echo "FAIL ${args[$next]}: not finished"
        done; rm -rf "${out:?}"; exit 143' TERM
  for i in "${!args[@]}"; do
    while [ "$(jobs -rp | wc -l)" -ge "$jobs" ]; do wait -n; done
    # The verdict is a file: no exit code to lose on the way, and none written means failed.
    { "$cmd" "${args[$i]}" && : >"$out/$i.ok"; } >"$out/$i" 2>&1 &
    pids[i]=$!
  done
  for ((; next < ${#args[@]}; next++)); do
    wait "${pids[$next]}" 2>/dev/null
    cat "$out/$next"
    [ -e "$out/$next.ok" ] || rc=1
  done
  trap - TERM
  rm -rf "${out:?}"
  return "$rc"
}
