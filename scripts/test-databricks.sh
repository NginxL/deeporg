#!/bin/bash
set -e
cd "$(dirname "$0")/../tests"

go test -v -timeout 10m -race -db=none -run '^TestDatabricksSimulator$' "$@" .
