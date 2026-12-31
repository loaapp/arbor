#!/usr/bin/env bash
# What a pull request changed of the migrations' files of record that it had no
# right to (docs/2026-12-29-design-migrations.md §3 and §4): a released line of
# schema.lock edited or gone, a golden shape (schema/shapes) that moved with no
# change to its migration. The base is the branch the pull request goes to; the
# comparison is TestMigrationsAgainstTheBase, which has nothing to compare with
# when run alone and skips, so this script is the one that runs it and fails
# when it did not run (go test -run of a name that matches nothing, or of a
# test that skips itself, exits 0).
#
#   scripts/migrations-against-base.sh [base ref, default origin/$GITHUB_BASE_REF, else origin/main]
#
# It fetches the ref when the checkout is shallow (a runner's), reads
# schema.lock and schema/shapes of it with git, and runs the test with
# ARBOR_BASE_DIR naming them. A base with no schema.lock is a failure: the
# comparison is made against a tree that has one.
set -euo pipefail

ref="${1:-origin/${GITHUB_BASE_REF:-main}}"
if ! git rev-parse --verify --quiet "${ref}^{commit}" >/dev/null; then
  branch="${ref#origin/}"
  git fetch --no-tags --depth=1 origin "+refs/heads/${branch}:refs/remotes/origin/${branch}"
fi
dir="$(mktemp -d "${RUNNER_TEMP:-${TMPDIR:-/tmp}}/migrations-base.XXXXXX")"
trap 'rm -rf "$dir"' EXIT
if ! git cat-file -e "${ref}:schema.lock" 2>/dev/null; then
  echo "::error::${ref} has no schema.lock: there is nothing to compare this tree's migrations with"
  exit 1
fi
git show "${ref}:schema.lock" > "$dir/schema.lock"
mkdir -p "$dir/schema/shapes"
git ls-tree -r --name-only "$ref" -- schema/shapes | while IFS= read -r f; do
  git show "${ref}:${f}" > "$dir/${f}"
done
log="$dir/test.log"
code=0
ARBOR_BASE_DIR="$dir" go test -count=1 -v -run '^TestMigrationsAgainstTheBase$' . > "$log" 2>&1 || code=$?
cat "$log"
if [ "$code" -ne 0 ]; then
  exit "$code"
fi
if ! grep -E '^--- PASS: TestMigrationsAgainstTheBase ' "$log" >/dev/null; then
  echo "::error::TestMigrationsAgainstTheBase did not run (renamed, or skipped): no comparison was made"
  exit 1
fi
echo "migrations-against-base: schema.lock and schema/shapes hold against ${ref}"
