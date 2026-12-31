# bash completions for sr. Candidates come from `sr _complete`.
# Works with the bash 3.2 that macOS ships.
_sr() {
    # Split the line ourselves, because bash breaks words at "=".
    local line="${COMP_LINE:0:COMP_POINT}" words cur value about prefix=""
    read -ra words <<<"$line"
    [[ "$line" == *[[:space:]] ]] && words+=("")
    cur="${words[${#words[@]}-1]}"
    if [[ "$cur" == *=* && "$COMP_WORDBREAKS" == *=* ]]; then
        prefix="${cur%"${cur##*=}"}"
    fi
    COMPREPLY=()
    while IFS=$'\t' read -r value about; do
        case "$value" in
            :files)
                compopt -o filenames 2>/dev/null
                while IFS= read -r value; do COMPREPLY+=("$value"); done < <(compgen -f -- "${cur#"$prefix"}") ;;
            :command)
                while IFS= read -r value; do COMPREPLY+=("$value"); done < <(compgen -c -- "$cur") ;;
            *)
                [[ "$value" == *= ]] && compopt -o nospace 2>/dev/null
                COMPREPLY+=("${value#"$prefix"}") ;;
        esac
    done < <(command sr _complete "${words[@]:1}" 2>/dev/null)
}
complete -F _sr sr
