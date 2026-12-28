#!/bin/sh
# Makes the project of the demo in a new directory: prepare.sh DIR
set -eu
root=$(cd "$(dirname "$0")/../.." && pwd)
mkdir "$1"
cd "$1"
cp -R "$root/examples/go-postgres/main.go" "$root/examples/go-postgres/schema.sql" \
	"$root/examples/go-postgres/effectdiff.yaml" "$root/examples/go-postgres/scenarios" .
sed 's|^module .*|module example.test/shop|' "$root/go.mod" >go.mod
cp "$root/go.sum" .
go mod tidy
git init -q -b main
git add -A
git -c user.name=demo -c user.email=demo@example.test commit -q -m shop
git apply "$root/docs/demo/change.patch"
