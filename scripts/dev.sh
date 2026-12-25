#!/usr/bin/env bash
set -euo pipefail

echo "Starting Cobweb development server..."
go run ./cmd/cobweb/main.go
