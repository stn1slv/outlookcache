#!/usr/bin/env bash
# Runs every fuzz test of the project for the given time each (default
# 30s). go test can fuzz only one test at a time, so this script finds them
# all. It goes on after a failure and fails at the end. Go writes the input
# that failed to testdata/fuzz/<test> in the package folder.
set -euo pipefail

fuzztime=${1:-30s}
count=0
failed=()
for pkg in $(go list ./...); do
	list=$(go test -list '^Fuzz' "$pkg")
	while read -r name; do
		[[ $name == Fuzz* ]] || continue
		count=$((count + 1))
		echo "== $name ($pkg)"
		go test -run '^$' -fuzz "^$name\$" -fuzztime "$fuzztime" "$pkg" || failed+=("$name")
	done <<<"$list"
done
if ((count == 0)); then
	echo "No fuzz test was found."
	exit 1
fi
if ((${#failed[@]})); then
	echo "Failed: ${failed[*]}"
	exit 1
fi
echo "$count fuzz tests passed."
