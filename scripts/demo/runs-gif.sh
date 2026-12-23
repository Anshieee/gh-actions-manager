#!/usr/bin/env bash
# Records the runs view on this repository and writes docs/runs.gif, the animation at the top of the README.
#
# It drives the view down the run list to the latest release run, into its job's steps down to "Build binaries", then a
# search of the log and the zoom. Besides what lib.sh needs, it takes a GitHub token as gh actions-manager finds one.
#
#	scripts/demo/runs-gif.sh [OUTPUT]   # default: docs/runs.gif
source "$(dirname "$0")/lib.sh"
out=${1:-$root/docs/runs.gif}
release='Release gh extension binaries'
step='Build binaries'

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

start "$root" "$work/gh-actions-manager"
wait_for '✓'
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
type_text linux
key Enter; sleep 0.4; cap 190
key n; sleep 0.3; cap 110
key n; sleep 0.3; cap 110
key z; sleep 0.4; cap 250            # zoom the log
finish "$out"
