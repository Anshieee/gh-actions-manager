#!/usr/bin/env bash
# Records the runs view on this repository and writes docs/runs.gif, the animation in the README.
#
# It drives the view in tmux: down the run list to the latest release run, into its job's steps down to "Build
# binaries", then a search of the log and the zoom. Each step is captured, drawn by main.go, and joined by
# ImageMagick.
#
# Needs tmux, ImageMagick 7 (magick), Go, DejaVu Sans Mono (FONT_DIR, default /usr/share/fonts/truetype/dejavu), and
# a GitHub token as gh actions-manager finds one.
#
#	scripts/demo/runs-gif.sh [OUTPUT]   # default: docs/runs.gif
set -euo pipefail

here=$(cd "$(dirname "$0")" && pwd)
root=$(cd "$here/../.." && pwd)
out=${1:-$root/docs/runs.gif}
font_dir=${FONT_DIR:-/usr/share/fonts/truetype/dejavu}
cols=120
rows=34
release='Release gh extension binaries'
step='Build binaries'

for tool in tmux magick go; do
	command -v "$tool" >/dev/null || { echo "runs-gif: $tool not found" >&2; exit 1; }
done
work=$(mktemp -d)
session=runs-gif-$$
trap 'tmux kill-session -t "$session" 2>/dev/null || true; rm -rf "$work"' EXIT

(cd "$root" && go build -o "$work/gh-actions-manager" .)
(cd "$here" && go build -o "$work/render" .)

n=0
fail() { echo "runs-gif: $*" >&2; exit 1; }
screen() { tmux capture-pane -t "$session" -p; }
key() { tmux send-keys -t "$session" "$@"; }
cap() { # cap DELAY: captures a frame, shown for DELAY hundredths of a second
	local name
	name=$(printf %03d "$n")
	tmux capture-pane -t "$session" -e -p >"$work/$name.ansi"
	echo "$name $1" >>"$work/delays"
	n=$((n + 1))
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
selected() { screen | grep -q "^│▌.*$1"; } # whether the selected row of the runs or the jobs pane matches $1
down_to() { # down_to PATTERN DELAY: moves down the focused list to PATTERN, capturing each row on the way
	local tries=0
	until selected "$1"; do
		tries=$((tries + 1))
		[ "$tries" -le 40 ] || fail "no '$1' in the list"
		key Down
		settle 0.5
		selected "$1" || cap "$2"
	done
}

tmux new-session -d -s "$session" -x "$cols" -y "$rows" -c "$root" -e COLORTERM=truecolor -e TERM=xterm-256color \
	"$work/gh-actions-manager"
for i in $(seq 150); do
	screen | grep -q '✓' && break
	sleep 0.2
done
settle 1

cap 220                              # the latest runs
down_to "$release" 70
settle 1; cap 160                    # the release run
key Tab; sleep 0.3; cap 90           # to the jobs
key Right; sleep 0.3; cap 130        # the job's steps
down_to "$step" 60                   # the log follows the selected step
cap 170
key Tab; sleep 0.3; cap 90           # to the log
key /; sleep 0.3; cap 50             # search it
for c in l i n u x; do
	key "$c"; sleep 0.15; cap 18
done
key Enter; sleep 0.4; cap 190
key n; sleep 0.3; cap 110
key n; sleep 0.3; cap 110
key z; sleep 0.4; cap 250            # zoom the log
key q

"$work/render" -cols "$cols" -rows "$rows" -font-dir "$font_dir" -o "$work" "$work"/*.ansi >/dev/null
args=()
while read -r name delay; do
	args+=(-delay "$delay" "$work/$name.png")
done <"$work/delays"
magick "${args[@]}" -loop 0 +dither -layers OptimizePlus "$out"
echo "wrote $out: $n frames, $(du -k "$out" | cut -f1) KB"
