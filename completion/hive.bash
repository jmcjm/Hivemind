# bash completion for hive. install.sh puts it in ~/.local/share/bash-completion/completions/hive,
# which bash-completion loads on the first Tab after 'hive'.
# What to offer comes from 'hive _complete' at every Tab, read from disk, so this file never goes
# stale when hive gains a command or a drone: the first line it prints is the kind (words, files,
# dirs, none), then for words one candidate per line, optionally a tab and a description.

_hive() {
  local cur cword
  local -a words reply
  # front:coord is one word: without bash-completion's helper, ':' would split it.
  if declare -F _get_comp_words_by_ref >/dev/null; then
    _get_comp_words_by_ref -n : cur words cword
  else
    words=("${COMP_WORDS[@]}"); cword=$COMP_CWORD; cur=${COMP_WORDS[COMP_CWORD]}
  fi
  local IFS=$'\n'
  reply=($(command hive _complete "$cword" "${words[@]}" 2>/dev/null))
  COMPREPLY=()
  case ${reply[0]:-} in
    files) compopt -o filenames 2>/dev/null; COMPREPLY=($(compgen -f -- "$cur")) ;;
    dirs)  compopt -o filenames 2>/dev/null; COMPREPLY=($(compgen -d -- "$cur")) ;;
    words)
      local line
      for line in "${reply[@]:1}"; do
        line=${line%%$'\t'*}
        [[ -n $line && $line == "$cur"* ]] && COMPREPLY+=("$line")
      done
      declare -F __ltrim_colon_completions >/dev/null && __ltrim_colon_completions "$cur" ;;
  esac
}
complete -F _hive hive
