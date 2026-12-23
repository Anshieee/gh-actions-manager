# What the recording scripts share: they drive the extension in tmux, capture each step, draw the captures with main.go,
# and join them with ImageMagick. Sourced, not run. It needs tmux, ImageMagick 7 (magick), Go, and DejaVu Sans Mono
# (FONT_DIR, default /usr/share/fonts/truetype/dejavu).
# shellcheck shell=bash
set -euo pipefail

here=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
root=$(cd "$here/../.." && pwd)
font_dir=${FONT_DIR:-/usr/share/fonts/truetype/dejavu}
cols=120
rows=34

fail() { echo "$(basename "$0"): $*" >&2; exit 1; }
for tool in tmux magick go; do
	command -v "$tool" >/dev/null || fail "$tool not found"
done
work=$(mktemp -d)
session=gif-$$
clean_up() {
	tmux kill-session -t "$session" 2>/dev/null || true
	rm -rf "$work"
}
trap clean_up EXIT

(cd "$root" && go build -o "$work/gh-actions-manager" .)
(cd "$here" && go build -o "$work/render" .)

n=0
start() { # start DIR COMMAND [ENV...]: runs COMMAND in DIR, for a new recording
	local dir=$1 command=$2 env=() e
	shift 2
	for e in COLORTERM=truecolor TERM=xterm-256color "$@"; do
		env+=(-e "$e")
	done
	tmux kill-session -t "$session" 2>/dev/null || true
	rm -rf "$work/frames"
	mkdir "$work/frames"
	n=0
	tmux new-session -d -s "$session" -x "$cols" -y "$rows" -c "$dir" "${env[@]}" "$command"
}
screen() { tmux capture-pane -t "$session" -p; }
key() { tmux send-keys -t "$session" "$@"; }
wait_for() { # wait_for PATTERN: until the screen shows it
	local i
	for i in $(seq 150); do
		screen | grep -qE -- "$1" && return
		sleep 0.1
	done
	screen >&2
	fail "no '$1' on the screen"
}
cap() { # cap DELAY: captures a frame, shown for DELAY hundredths of a second
	local name
	name=$(printf %03d "$n")
	tmux capture-pane -t "$session" -e -p >"$work/frames/$name.ansi"
	echo "$name $1" >>"$work/frames/delays"
	n=$((n + 1))
}
type_text() { # type_text TEXT: types it, capturing each character
	local i
	for ((i = 0; i < ${#1}; i++)); do
		key -l "${1:i:1}"
		sleep 0.1
		cap 9
	done
}
settle() { # waits a moment, then until the view has loaded what it asked for
	sleep "${1:-0.4}"
	local i
	for i in $(seq 100); do
		screen | grep -qE 'loading…|refreshing…' || break
		sleep 0.2
	done
	sleep 0.2
}
finish() { # finish OUTPUT: joins the frames
	"$work/render" -cols "$cols" -rows "$rows" -font-dir "$font_dir" -o "$work/frames" "$work"/frames/*.ansi >/dev/null
	local args=() name delay
	while read -r name delay; do
		args+=(-delay "$delay" "$work/frames/$name.png")
	done <"$work/frames/delays"
	magick "${args[@]}" -loop 0 +dither -layers OptimizePlus "$1"
	echo "wrote $1: $n frames, $(du -k "$1" | cut -f1) KB"
}
