#!/usr/bin/env bash
# verify.sh — CI gate: ensure generated files are up to date with the committed source.
#
# Usage: hack/verify.sh
# Exit code 0: everything is up to date.
# Exit code 1: generated files differ from committed; details printed to stderr.

set -euo pipefail

cd "$(git rev-parse --show-toplevel)"

if [ -n "$(git status --porcelain)" ]; then
    echo "ERROR: working tree is dirty before generate; commit or stash first." >&2
    exit 1
fi

echo "Running go generate..."
go generate ./...

echo "Checking for uncommitted changes in generated files..."
if ! git diff --exit-code || [ -n "$(git status --porcelain)" ]; then
    echo ""
    echo "ERROR: Generated files are out of date." >&2
    echo "Run 'go generate ./...' and commit the result." >&2
    exit 1
fi

echo "OK: all generated files are up to date."
