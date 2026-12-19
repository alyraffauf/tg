set -gx PATH (string split : -- $DEMO_PATH)
command -s tg > $XDG_RUNTIME_DIR/executable
set -g fish_greeting
set -g fish_history ''
set -g fish_autosuggestion_enabled 0
set -g fish_color_command 94e2d5 --bold
set -g fish_color_param dce4ff
set -g fish_color_option cba6f7
set -g fish_color_quote f9e2af
set -g fish_color_operator 89b4fa
set -g fish_color_end 89b4fa
set -g fish_color_error f38ba8
set -g fish_color_redirection fab387
function fish_prompt
    set_color -o b4befe
    echo -n '❯ '
    set_color normal
end

function record_result --on-event fish_postexec
    echo $pipestatus >> $XDG_RUNTIME_DIR/results
end
touch $XDG_RUNTIME_DIR/results
