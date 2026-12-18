# tab.zsh <fpath-dir> <line> — types <line> and one Tab into an interactive 'zsh -f' that loaded
# completion from <fpath-dir> through compinit, as a login shell does. Prints what the terminal showed
# (a listing, when the Tab offered several candidates), then the command line after the Tab as
# BUF:<line>:END. compinit -u: compinit asks before it loads from a group- or world-writable fpath
# directory, and that prompt, on a machine that has one (the CI runner hung there), would wait forever.
zmodload zsh/zpty || exit 2
zpty -b z "zsh -f -i"
zpty -w z "PS1='>'; fpath=(${(q)1} \$fpath); autoload -Uz compinit; compinit -u -D; LISTMAX=1000; print READY"
zpty -r z out '*READY*'
zpty -r z out '*>'
zpty -n -w z "$2"$'\t'
sleep 0.5
zpty -n -w z $'\C-a'"echo BUF:"$'\C-e'":END"$'\n'
sleep 0.3
local all="" chunk
while zpty -r -t z chunk; do all+=$chunk; done
zpty -d z
print -r -- "$all" | tr -d '\r' | sed 's/\x1b\[[0-9;?]*[a-zA-Z]//g'
