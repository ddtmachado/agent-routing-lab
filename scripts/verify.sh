#!/usr/bin/env bash
set -euo pipefail

cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.."
for tool in go gofmt golangci-lint; do
    if ! command -v "$tool" >/dev/null 2>&1; then
        echo "Required tool not found: $tool" >&2
        exit 1
    fi
done

files="$(gofmt -l cmd internal)"
if [[ -n "$files" ]]; then
    printf 'Unformatted files:\n%s\n' "$files" >&2
    exit 1
fi
bash -n scripts/demo.sh scripts/verify.sh
golangci-lint run
go vet ./...
go test ./... -count=1
go build ./cmd/...
go run golang.org/x/vuln/cmd/govulncheck@v1.11.0 ./...
bash scripts/demo.sh --smoke
