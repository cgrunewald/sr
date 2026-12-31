# fish completions for sr. Candidates come from `sr _complete`.
function __sr_complete
    set -l words (commandline -opc) (commandline -ct)
    for line in (command sr _complete $words[2..-1] 2>/dev/null)
        switch $line
            case ':files*'
                __fish_complete_path (commandline -ct)
            case ':command*'
                complete -C (commandline -ct)
            case '*'
                echo $line
        end
    end
end

complete -c sr -e
complete -c sr -f -k -a '(__sr_complete)'
