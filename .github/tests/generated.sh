#!/usr/bin/env bash
set -euo pipefail

repo=$(pwd)
lathe=$1
work=$(mktemp -d "$2/generated.XXXXXX")
cd "$work"
"$lathe" skill install --scope user --agent codex --yes --force --dry-run
"$lathe" skill install --scope project --agent codex --yes
cmp .agents/skills/lathe/SKILL.md "$repo/internal/latheskill/lathe/SKILL.md"

mkdir previous
git -C "$repo" archive 65de146695a03ff6acb777fc423f794cdf8211e6 | tar -x -C previous
(cd previous && go build -o ../old-lathe ./cmd/lathe)
cd previous/examples/petstore
"$work/old-lathe" codegen -cache fixtures -overlay overlays
go mod tidy
go build -o "$work/original" ./cmd/petstore
"$work/original" __lathe verify --json | jq -e '.ok and .provenance.schema_version == 25'
go mod edit -replace "github.com/lathe-cli/lathe=$repo"
go mod tidy
go build -o "$work/mixed" ./cmd/petstore
status=0
"$work/mixed" __lathe verify --json > "$work/error.json" 2>&1 || status=$?
test "$status" = 1
jq -e '.error.hint | contains("re-run code generation")' "$work/error.json"
"$lathe" codegen -cache fixtures -overlay overlays
go build -o "$work/updated" ./cmd/petstore
"$work/updated" __lathe verify --json | jq -e '.ok and .provenance.schema_version == 29 and .provenance.catalog_schema_version == 36'

cd "$work"
cp -R "$repo/examples/petstore" proto
cd proto
go mod edit -replace "github.com/lathe-cli/lathe=$repo"
"$lathe" bootstrap -sources "$repo/.github/tests/proto/sources.yaml"
go mod tidy
go build -o "$work/accounts" ./cmd/petstore
"$work/accounts" __lathe verify --json | jq -e '.ok and .provenance.sources[0].backend == "proto"'
"$work/accounts" commands show accounts get-account --json |
  jq -e '.http.method == "GET" and .http.path_template == "/v1/accounts/{id}" and .mutation == "read"'
