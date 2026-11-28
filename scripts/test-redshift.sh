#!/bin/bash
set -e
cd "$(dirname "$0")/../tests"
echo "Running Redshift tests..."

export GRAPHJIN_REDSHIFT_MOCK="${GRAPHJIN_REDSHIFT_MOCK:-1}"
export GRAPHJIN_REDSHIFT_BACKEND="${GRAPHJIN_REDSHIFT_BACKEND:-duckdb}"
export GRAPHJIN_REDSHIFT_FALLBACK="${GRAPHJIN_REDSHIFT_FALLBACK:-strict}"
export GOCACHE="${GOCACHE:-/tmp/go-build}"

if [ "$GRAPHJIN_REDSHIFT_MOCK" = "1" ]; then
	echo "Using Redshift simulator (${GRAPHJIN_REDSHIFT_BACKEND} backend)"
else
	: "${GJ_LIVE_REDSHIFT_DSN:?Set GJ_LIVE_REDSHIFT_DSN for live Redshift}"
	: "${GJ_LIVE_REDSHIFT_GRAPHQL:?Set GJ_LIVE_REDSHIFT_GRAPHQL to a read query against the cluster}"
	go test -v -timeout 3m -run '^TestLiveWarehouseRead$/^redshift$' "$@" ../serv
	exit
fi

go test -v -timeout 30m -race -db=redshift -run '^TestRedshift' "$@" .
