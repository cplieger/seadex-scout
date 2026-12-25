#!/bin/sh
# Writes openapi.json, which the program hands out as its description. Run it
# with "go generate" when a call, its types or their comments change.
set -eu
[ -s openapi.json ] || : > openapi.json
go run . -describe openapi.json
