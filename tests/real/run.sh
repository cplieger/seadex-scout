#!/usr/bin/env bash
# The app beside a real Sonarr 5 and a real Sonarr 4, all of them thrown away
# afterwards. It follows the README step by step: start, connect, check, read,
# give Sonarr the feed, make a copy and bring it back. Needs Docker, jq and the
# internet; run it on a machine that is thrown away too.
set -euo pipefail
cd "$(dirname "$0")/../.."
sonarr5=ghcr.io/hotio/sonarr:nightly-5.0.0.3041@sha256:d095bb8069e4822b531d301975f17cfaf2354f51b6fd8175b363dea8fe063e67
sonarr4=ghcr.io/hotio/sonarr:release-4.0.20.3014@sha256:897fc0a09c9949438d2763d9ee43ea40b052533f1d515a84101c91e75ed2dd04
radarr=ghcr.io/hotio/radarr:release-7.1.2.11103@sha256:c953b516b76f7966c649447e9528599e33febad1a361182775cdcee1c61c22c4
python=python:3.14-alpine
failed=0
want() { if [ "$2" = "$3" ]; then printf 'ok    %-58s %s\n' "$1" "$2"; else
  printf 'WRONG %-58s %s, want %s\n' "$1" "$2" "$3"
  failed=1
fi; }
scout() { docker exec -i seadex-scout /seadex-scout "$@"; }
# Whatever ends this early, the app's own words say why.
# shellcheck disable=SC2329 # called by the trap
ending() {
  [ $? = 0 ] || docker logs seadex-scout 2>&1 | grep -v '"msg":"http"' | tail -40
}
trap ending EXIT
until_ok() {
  for _ in $(seq "$1"); do
    "${@:2}" >/dev/null 2>&1 && return 0
    sleep 2
  done
  echo "gave up waiting: ${*:2}" >&2
  return 1
}

docker build -q -t ghcr.io/cplieger/seadex-scout:next . >/dev/null
docker compose -p house up -d --quiet-pull
until_ok 30 sh -c 'docker inspect -f "{{.State.Health.Status}}" seadex-scout | grep -q "^healthy"'
want "the container is healthy as its own user" "$(docker inspect -f '{{.State.Health.Status}} {{.Config.User}}' seadex-scout)" "healthy nonroot:nonroot"

# As a hardened home runs it: another user, nothing writable but /data, no
# rights and no port.
strict=$(mktemp -d)
sudo chown 1000:1000 "$strict"
docker run -d --name strict --user 1000:1000 --read-only --cap-drop ALL --security-opt no-new-privileges:true --memory 512m --pids-limit 64 \
  --tmpfs /tmp:size=16m,mode=1777,noexec,nosuid,nodev -v "$strict:/data" ghcr.io/cplieger/seadex-scout:next >/dev/null
until_ok 30 sh -c 'docker inspect -f "{{.State.Health.Status}}" strict | grep -q "^healthy"'
want "it runs read-only, as another user, without rights" "$(docker exec strict /seadex-scout call library.list | jq -c .missing_sources)" '["comparison"]'
docker rm -f strict >/dev/null

# Sonarr 5 and the stand-in for Prowlarr stand in the app's network, Sonarr 4
# in another one.
docker network create elsewhere >/dev/null
docker run -d --name prowlarr --network house_default -v "$PWD/tests/real/nyaa.py:/nyaa.py:ro" $python python -I /nyaa.py >/dev/null
declare -A key
start() { # name image network port inside
  key[$1]=$(openssl rand -hex 16)
  docker volume create "$1" >/dev/null
  docker run --rm -v "$1:/config" $python sh -c "echo '<Config><ApiKey>${key[$1]}</ApiKey></Config>' > /config/config.xml && chown -R 1000:1000 /config"
  docker run -d --name "$1" --network "$3" -p "127.0.0.1:$4:${5:-8989}" -v "$1:/config" "$2" >/dev/null
}
start sonarr5 $sonarr5 house_default 18985
start sonarr4 $sonarr4 elsewhere 18984
start radarr $radarr house_default 18978 7878
docker run -d --name cut --network house_default -v "$PWD/tests/real/cut.py:/cut.py:ro" $python python -I /cut.py radarr 7878 >/dev/null
sonarr() { # name port version method path [body]
  curl -sS --fail-with-body -X "$4" -H "X-Api-Key: ${key[$1]}" -H 'Content-Type: application/json' ${6:+-d "$6"} "http://127.0.0.1:$2/api/$3$5"
}
until_ok 60 sonarr sonarr5 18985 v3 GET /system/status
until_ok 60 sonarr sonarr4 18984 v3 GET /system/status
until_ok 60 sonarr radarr 18978 v3 GET /system/status

add_series() { # name port
  docker exec "$1" sh -c 'mkdir -p /tv && chown 1000:1000 /tv'
  sonarr "$1" "$2" v3 POST /rootfolder '{"path":"/tv"}' >/dev/null
  local found
  found=$(sonarr "$1" "$2" v3 GET '/series/lookup?term=tvdb:424536' | jq -c '.[0] + {qualityProfileId:1,rootFolderPath:"/tv",monitored:true,seasonFolder:true,seriesType:"anime",addOptions:{searchForMissingEpisodes:false}}')
  sonarr "$1" "$2" v3 POST /series "$found" | jq -r .title
}
want "Sonarr 5 has a series" "$(add_series sonarr5 18985)" "Frieren: Beyond Journey's End"
want "Sonarr 4 has a series" "$(add_series sonarr4 18984)" "Frieren: Beyond Journey's End"
add_film() {
  docker exec radarr sh -c 'mkdir -p /films && chown 1000:1000 /films'
  sonarr radarr 18978 v3 POST /rootfolder '{"path":"/films"}' >/dev/null
  local found
  found=$(sonarr radarr 18978 v3 GET '/movie/lookup/tmdb?tmdbId=378064' | jq -c '. + {qualityProfileId:1,rootFolderPath:"/films",monitored:true,minimumAvailability:"released",addOptions:{searchForMovie:false}}')
  sonarr radarr 18978 v3 POST /movie "$found" | jq -r .title
}
want "Radarr has a film" "$(add_film)" "A Silent Voice: The Movie"
# A folder takes the place of a download program: what is fetched lies there.
add_folder() { # name port
  docker exec "$1" sh -c 'mkdir -p /fetched /done && chown 1000:1000 /fetched /done'
  local form
  form=$(sonarr "$1" "$2" v3 GET /downloadclient/schema | jq -c '[.[]|select(.implementation=="TorrentBlackhole")][0] | .name="folder" | .enable=true
    | .fields |= map(if .name=="torrentFolder" then .value="/fetched" elif .name=="watchFolder" then .value="/done" else . end) | del(.presets)')
  sonarr "$1" "$2" v3 POST /downloadclient "$form" | jq -r '.name // (.[0].errorMessage)'
}
want "Sonarr 5 has a folder to fetch into" "$(add_folder sonarr5 18985)" folder
want "Sonarr 4 has one" "$(add_folder sonarr4 18984)" folder
want "Radarr has one" "$(add_folder radarr 18978)" folder
fetched() { docker exec "$1" sh -c 'ls /fetched | grep -c "\.torrent$"' || true; }
sleep 10 # it fetches the episodes on its own

connect() { # name tag url: Sonarr alone
  jq -n --arg tag "$2" --arg url "$3" --arg key "${key[$1]}" '{"If-Match":$tag,
    servers:[{id:"",kind:"sonarr",url:$url,public_url:"",key:{value:$key},only_tags:[],skip_tags:[]}],
    prowlarr:{nyaa_url:"http://prowlarr:9696/1/api",animebytes_url:""},animebytes:{account:false}}' | scout call settings.save_connections -
}
# shellcheck disable=SC2329 # called through until_ok
idle() { scout call jobs.list | jq -e '([.items[]|select(.kind=="full_check" and .ended!=null)]|length)>='"$1"' and all(.items[]; .ended!=null)'; }
want "a wrong address is named" "$(connect sonarr5 '"default"' http://nobody:8989 | jq -r '.fields[0]|.path+" "+.code')" "servers[0].url no_answer"
want "connected to Sonarr 5" "$(connect sonarr5 '"default"' http://sonarr5:8989 | jq -r '.value.servers[0].key.set')" true
last() { scout call jobs.list | jq -c '[.items[]|select(.kind=="full_check")][0]|{state,code,started,ended}'; }
# GitHub limits what this machine's address may ask for, and gives the ID map.
# The app tries again after a quarter of an hour; nobody waits that long here.
checked() {
  local said
  sleep 5 # until the app has begun it
  for _ in 1 2 3 4 5 6 7 8; do
    until_ok 120 idle 1
    said=$(last)
    echo "$said"
    case $said in *id_map_away*) ;; *) return 0 ;; esac
    sleep 60
    scout run full_check.start >/dev/null || true
  done
}
checked
season() { scout call library.list '{"name":"frieren"}' | jq -er '[.items[]|select(.season==1)][0]|select(.)|.name+" "+.verdict'; }
want "Sonarr 5's season stands in the list" "$(season)" "Frieren: Beyond Journey's End no_file"
want "nothing is missing" "$(scout call library.list | jq -c '.missing_sources')" null

secret=$(scout call feed.show | jq -r '.items[]|select(.name=="nyaa").secret')
echo "::add-mask::$secret"
add_feed() { # name port url category
  local form
  form=$(sonarr "$1" "$2" v3 GET /indexer/schema | jq -c --arg url "$3" --arg key "$secret" --argjson cat "${4:-5070}" '[.[]|select(.implementation=="Torznab")][0]
    | .name="SeaDex" | .enableRss=true | .enableAutomaticSearch=true | .enableInteractiveSearch=true
    | .fields |= map(if .name=="baseUrl" then .value=$url elif .name=="apiPath" then .value="/api" elif .name=="apiKey" then .value=$key
        elif .name=="animeStandardFormatSearch" then .value=true elif .name=="categories" or .name=="animeCategories" then .value=[$cat] else . end) | del(.presets)')
  sonarr "$1" "$2" v3 POST /indexer "$form" | jq -r '.name // (.[0].errorMessage)'
}
here=$(ip -4 route get 1.1.1.1 | sed -n 's/.* src \([0-9.]*\).*/\1/p')
want "Sonarr 5 takes the feed by the container's name" "$(add_feed sonarr5 18985 http://seadex-scout:9118/nyaa)" SeaDex
want "Sonarr 4 takes it from another network by the machine's address" "$(add_feed sonarr4 18984 "http://$here:9118/nyaa")" SeaDex
offers() { # name port
  local id
  id=$(sonarr "$1" "$2" v3 GET /series | jq '.[0].id')
  sonarr "$1" "$2" v3 GET "/release?seriesId=$id&seasonNumber=1" | jq -c '[.[]|[.title,.fullSeason,.seasonNumber,.quality.quality.name]]'
}
answer='[["Frieren: Beyond Journey'"'"'s End S01 1080p BluRay Remux Dual Audio [PMR]",true,1,"Bluray-1080p Remux"]]'
want "Sonarr 5 finds SeaDex's release and no other" "$(offers sonarr5 18985)" "$answer"
want "Sonarr 4 finds SeaDex's release and no other" "$(offers sonarr4 18984)" "$answer"

# One season to Sonarr 5, one film to Radarr through a line that is cut as soon
# as Radarr was told to fetch it.
send() { # name season: sends SeaDex's best release for it and prints how it ended
  local one job
  one=$(scout call library.list "{\"name\":\"$1\"}" | jq -c --argjson s "$2" '[.items[]|select(.season==$s)][0]|{id,url:[.releases[]|select(.tracker=="Nyaa" and .best)][0].url}')
  job=$(scout call send.start "$one" | jq -r '.id // .job.id // .code')
  for _ in $(seq 200); do
    scout call jobs.get "{\"id\":\"$job\"}" | jq -e '.ended!=null' >/dev/null 2>&1 && break
    sleep 5
  done
  scout call releases.sent | jq -r --argjson one "$one" '[.items[]|select(.line==$one.id)][0]|.state+" "+.why'
}
want "a season goes to Sonarr 5" "$(send frieren 1)" "sent "
want "and is fetched once" "$(fetched sonarr5)" 1
want "sending it again is refused" "$(scout call send.start "$(scout call releases.sent | jq -c '.items[0]|{id:.line,url}')" | jq -r .code)" already_sent
want "Radarr takes the feed" "$(add_feed radarr 18978 http://seadex-scout:9118/nyaa 2000)" SeaDex
servers() { # kind url key: a further server, or another of that kind in its place
  local tag
  tag=$(scout call settings.get_connections 2>&1 >/dev/null | sed -n 's/.*"If-Match": //p')
  scout call settings.get_connections 2>/dev/null | jq -c --argjson tag "$tag" --arg kind "$1" --arg url "$2" --arg key "$3" '{"If-Match":$tag}+.value
    | .servers=[.servers[]|select(.kind!=$kind)]+[{id:"",kind:$kind,url:$url,public_url:"",key:{value:$key},only_tags:[],skip_tags:[]}]' \
    | scout call settings.save_connections - 2>/dev/null | jq -r --arg kind "$1" '[.value.servers[]?|select(.kind==$kind)][0].key.set // .'
}
want "connected to Radarr through the line that gets cut" "$(servers radarr http://cut:7878 "${key[radarr]}")" true
checked
film=$(send silent 0)
want "the answer got lost, so it stays open" "$film" "open "
want "Radarr has fetched it" "$(fetched radarr)" 1
scout run full_check.start >/dev/null
want "the next check finds it in Radarr's history" "$(scout call releases.sent | jq -r '[.items[]|select(.season==0)][0].state')" sent
want "and it was fetched once" "$(fetched radarr)" 1

scout call copy.start >/dev/null
until_ok 30 sh -c "docker exec seadex-scout /seadex-scout call copies.list | jq -e '.items|length>0'"
copy=$(scout call copies.list | jq -r '.items[0].name')
docker compose -p house stop -t 20 2>/dev/null
want "it stops when it is told to" "$(docker inspect -f '{{.State.ExitCode}}' seadex-scout)" 0
want "a copy comes back" "$(docker compose -p house run --rm -T seadex-scout restore "$copy" 2>/dev/null | grep -c 'app.db is back')" 1
docker compose -p house up -d 2>/dev/null
until_ok 60 sh -c 'docker inspect -f "{{.State.Health.Status}}" seadex-scout | grep -q "^healthy"'
want "with the same feed secret" "$(scout call feed.show | jq -r '.items[]|select(.name=="nyaa").secret' | cmp -s - <(echo "$secret") && echo same)" same
checked
want "and the list is filled again" "$(season)" "Frieren: Beyond Journey's End no_file"
want "Sonarr 5 finds the release again" "$(offers sonarr5 18985)" "$answer"
want "what was sent is still known" "$(scout call releases.sent | jq -c '[.items[].state]')" '["sent","sent"]'

# The same season to Sonarr 4, which asks for every episode by itself.
docker network connect house_default sonarr4
want "connected to Sonarr 4" "$(servers sonarr http://sonarr4:8989 "${key[sonarr4]}")" true
checked
want "a season goes to Sonarr 4" "$(send frieren 1)" "sent "
want "and is fetched once there" "$(fetched sonarr4)" 1
want "a quick check asks SeaDex for what changed" "$(scout run quick_check.start | jq -r .state)" "done"
want "nothing is wrong" "$(scout call problems.list | jq -c '[.items[].code]')" '[]'
docker stop -t 5 radarr >/dev/null
scout run full_check.start >/dev/null || true
want "Radarr away is said" "$(scout call problems.list | jq -c '[.items[].code]')" '["library_away"]'
want "and its film stays in the list" "$(scout call library.list '{"name":"silent"}' | jq .total)" 1
docker start radarr >/dev/null
until_ok 60 sonarr radarr 18978 v3 GET /system/status
scout run full_check.start >/dev/null || true
want "and it goes when Radarr is back" "$(scout call problems.list | jq -c '[.items[].code]')" '[]'
want "no key and no secret in the log" "$(docker logs seadex-scout 2>&1 | grep -c -e "$secret" -e "${key[sonarr5]}" -e "${key[sonarr4]}" -e "${key[radarr]}")" 0
exit $failed
