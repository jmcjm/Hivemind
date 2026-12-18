# tests/fake-herdr/calllog.sh — sourced by the stand-ins: fake_call_log <program> <args...> appends
# one JSON array per call, ["<program>","<arg>",...], to $FAKE_HERDR_LOG.jsonl. The plain log keeps
# its space-joined lines for the substring assertions; this one keeps every argument whole (one with
# spaces, a newline, a quote or a leading dash), for exact assertions and the goldens.
_fake_json_str() {
  local s="$1" out="" c i
  s=${s//\\/\\\\}; s=${s//\"/\\\"}
  s=${s//$'\n'/\\n}; s=${s//$'\t'/\\t}; s=${s//$'\r'/\\r}
  if [[ "$s" == *[$'\x01'-$'\x1f']* ]]; then
    for ((i = 0; i < ${#s}; i++)); do
      c=${s:i:1}
      case "$c" in
        [$'\x01'-$'\x1f']) printf -v c '\\u%04x' "'$c" ;;
      esac
      out+=$c
    done
    s=$out
  fi
  printf '"%s"' "$s"
}
fake_call_log() {
  local log="${FAKE_HERDR_LOG:?FAKE_HERDR_LOG must be set}.jsonl" line="[" sep="" a
  for a in "$@"; do line+="$sep$(_fake_json_str "$a")"; sep=","; done
  printf '%s]\n' "$line" >> "$log"
}
