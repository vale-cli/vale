#!/usr/bin/env bash
#
# Times Vale builds over real documentation, each project linted with the
# configuration it ships, at a pinned revision. These are the projects and
# revisions behind https://vale.sh/features/speed.
#
#   testdata/bench/corpus.sh <workdir> <label>=<vale binary> [<label>=<binary>...]
#
# Prints a Markdown table: for each project and build, the best wall-clock
# time of RUNS runs (default 3), the CPU time of that run, and the alerts
# by level. The first build named is the one the others are compared with.
set -euo pipefail

work=${1:?a directory to keep the projects in}
shift
[ $# -gt 0 ] || { echo "name at least one build: label=path" >&2; exit 2; }
runs=${RUNS:-3}

# name | clone URL | revision | sparse path | target | glob
projects='
docker|https://github.com/docker/docs.git|86dd043ec732a317c7f6f441d1b47a3620fa7b2d||content/|
gitlab|https://gitlab.com/gitlab-org/gitlab.git|57f859d1048ace9388e66c8294345feaed001d2f|doc|doc/|!*graphql/reference*
ti|https://github.com/TexasInstruments/processor-sdk-doc.git|ccab88e745d8b183c9ecd9cd614155aea3125254||.|
circleci|https://github.com/circleci/circleci-docs.git|6ae1fec92fcf6a5e5272b33ff0b30356840bfe7e||.|
'

mkdir -p "$work"
work=$(cd "$work" && pwd)

fetch() { # name url revision sparse
  local dir=$work/$1
  [ -d "$dir/.git" ] && [ "$(git -C "$dir" rev-parse HEAD 2>/dev/null)" = "$3" ] && return
  rm -rf "$dir"
  git init -q "$dir"
  git -C "$dir" remote add origin "$2"
  if [ -n "$4" ]; then
    # Only the documentation, and the files at the root.
    git -C "$dir" config remote.origin.promisor true
    git -C "$dir" config remote.origin.partialclonefilter blob:none
    git -C "$dir" sparse-checkout set "$4"
    git -C "$dir" fetch -q --depth 1 --filter=blob:none origin "$3"
  else
    git -C "$dir" fetch -q --depth 1 origin "$3"
  fi
  git -C "$dir" checkout -q FETCH_HEAD
}

# levels prints "suggestions warnings errors" from Vale's JSON.
levels() {
  python3 -c '
import json, sys
n = {"suggestion": 0, "warning": 0, "error": 0}
for alerts in json.load(open(sys.argv[1])).values():
    for a in alerts:
        n[a["Severity"]] += 1
print(n["suggestion"], n["warning"], n["error"])' "$1"
}

first=${1%%=*}
echo "| Project | Build | Wall (s) | CPU (s) | vs. $first | Suggestions | Warnings | Errors |"
echo "| --- | --- | ---: | ---: | ---: | ---: | ---: | ---: |"

echo "$projects" | while IFS='|' read -r name url rev sparse target glob; do
  [ -n "$name" ] || continue
  fetch "$name" "$url" "$rev" "$sparse"
  cd "$work/$name"
  base=""
  for build in "$@"; do
    label=${build%%=*}
    bin=$(cd "$OLDPWD" && cd "$(dirname "${build#*=}")" && pwd)/$(basename "${build#*=}")
    # The styles a project names but does not keep in its repository.
    if grep -q '^Packages' .vale.ini && [ ! -f .synced ]; then
      "$bin" sync >/dev/null && touch .synced
    fi
    # Only the project's configuration, whatever this machine has.
    args=(--no-global --no-exit --output=JSON)
    [ -n "$glob" ] && args+=("--glob=$glob")
    best="" cpu=""
    for _ in $(seq "$runs"); do
      TIMEFORMAT='%R %U %S'
      t=$( { time "$bin" "${args[@]}" "$target" >"$work/$name.$label.json"; } 2>&1 | tail -1 )
      read -r real user sys <<<"$t"
      if [ -z "$best" ] || [ "$(echo "$real < $best" | bc)" = 1 ]; then
        best=$real
        cpu=$(echo "$user + $sys" | bc)
      fi
    done
    [ -n "$base" ] || base=$best
    read -r s w e <<<"$(levels "$work/$name.$label.json")"
    ratio=$(echo "scale=2; $best / $base" | bc)
    echo "| $name | $label | $best | $cpu | ${ratio}x | $s | $w | $e |"
  done
  cd "$OLDPWD"
done
