#compdef sr
# zsh completions for sr. Candidates come from `sr _complete`.
_sr() {
    local line value about ret=1
    local -a plain open
    for line in "${(@f)$(command sr _complete "${(@Q)words[2,CURRENT-1]}" "${(Q)PREFIX}" 2>/dev/null)}"; do
        value="${line%%$'\t'*}" about="${line#*$'\t'}"
        case "$value" in
            '') ;;
            :files) _files && ret=0 ;;
            :command) _command_names -e && ret=0 ;;
            *=) open+=("${value//:/\\:}:$about") ;;
            *) plain+=("${value//:/\\:}:$about") ;;
        esac
    done
    (( $#plain )) && _describe -V 'sr' plain && ret=0
    (( $#open )) && _describe -V 'option' open -S '' && ret=0
    return ret
}
# Run when autoloaded from fpath, register when sourced.
if [[ "${funcstack[1]}" == _sr ]]; then
    _sr "$@"
else
    compdef _sr sr
fi
