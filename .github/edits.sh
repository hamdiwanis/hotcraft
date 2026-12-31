#!/bin/bash
# Runs a third of the end-to-end tests: edits.sh 1, 2 or 3, then options for go test.
set -euo pipefail
names=$(go test ./e2e -list . | awk -v part="$1" '/^Test/ && ++n % 3 == part - 1' | paste -sd '|' -)
[ -n "$names" ]
shift
exec go test ./e2e -count=1 -v -run "^($names)\$" "$@"
