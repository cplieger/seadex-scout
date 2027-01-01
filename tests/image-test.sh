#!/usr/bin/env bash
# A container that would lose what it saves at its next update stops at once and says why:
# nobody has mounted /data, or it is a volume without a name.
# Usage: tests/image-test.sh [IMAGE] (default: seadex-scout:smoke)
# What a running container does is tests/image-smoke.conf's part.
set -euo pipefail

IMAGE="${1:-seadex-scout:smoke}"
ID="smoke-seadex-scout-$$"

cleanup() {
  docker rm -f -v "$ID" >/dev/null 2>&1 || true
  docker volume rm "$ID" >/dev/null 2>&1 || true
}
trap cleanup EXIT

fail() {
  printf 'FAIL: %s\n' "$*" >&2
  docker logs "$ID" 2>&1 | tail -20 >&2 || true
  exit 1
}

# run DOCKER_ARG...
run() {
  docker run -d --name "$ID" --network none "$@" "$IMAGE" >/dev/null
}

# stops WHAT WHY DOCKER_ARG... -- the container ends by itself within 20s, and so does its
# second start, and its log says WHY and what to do.
stops() {
  local what=$1 why=$2 start rc
  shift 2
  run "$@"
  for start in first second; do
    rc=$(timeout 20 docker wait "$ID") || fail "it runs on with $what, $start start"
    [ "$rc" = 1 ] || fail "it ends with $rc with $what, want 1"
    [ "$start" = second ] || docker start "$ID" >/dev/null
  done
  [ "$(docker logs "$ID" 2>&1 | grep -cE '"msg":"app.server.start_failed".*"fix":"the data folder is not mounted.*'"$why")" = 2 ] \
    || fail "the log does not say at each start what to do with $what"
  docker rm -f -v "$ID" >/dev/null
  printf 'refused: %s\n' "$what"
}

stops 'no mount' '/data/sqlite-live is a part of the container'
stops 'the folder of version 2 as the user of the example' '/data/sqlite-live is a part of the container' \
  --user 1000:1000 --tmpfs /config:uid=1000,gid=1000
stops 'a volume without a name' '/data/sqlite-live is in a volume without a name' -v /data
stops 'a key file elsewhere and no mount for the data' '/data/sqlite-live is a part of the container' \
  --tmpfs /keys:mode=1777 -e KEY_PATH=/keys/seadex-scout.key

# starts WHAT DOCKER_ARG... -- the container gets healthy.
starts() {
  local what=$1
  shift
  run --health-interval 1s "$@"
  for _ in $(seq 1 40); do
    [ "$(docker inspect -f '{{.State.Health.Status}}' "$ID")" = healthy ] && break
    sleep 0.5
  done
  [ "$(docker inspect -f '{{.State.Health.Status}}' "$ID")" = healthy ] || fail "it is not healthy with $what"
  docker rm -f -v "$ID" >/dev/null
  docker volume rm "$ID" >/dev/null 2>&1 || true
  printf 'started: %s\n' "$what"
}

# Neither needs an owner or a mode, whoever the container runs as.
for user in 65532 1000; do
  starts "a named volume as $user" --user "$user:$user" -v "$ID:/data"
  starts "a tmpfs as $user" --user "$user:$user" --tmpfs /data
done

printf 'seadex-scout image test: ok\n'
