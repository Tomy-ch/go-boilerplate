#!/bin/sh
set -eu

usage() {
  printf '%s\n' \
    '使い方: sh .codex/scripts/runtime-check.sh start|stop|ps|port|logs' \
    '        sh .codex/scripts/runtime-check.sh get|head|get-trace /PATH [SEEDED_SUBJECT]' >&2
  exit 2
}

[ "$#" -ge 1 ] || usage
operation=$1
shift
case "$operation" in
  start|stop|ps|port|logs) [ "$#" -eq 0 ] || usage ;;
  get|head|get-trace)
    [ "$#" -ge 1 ] && [ "$#" -le 2 ] || usage
    case "$1" in /*) ;; *) usage ;; esac
    ;;
  *) usage ;;
esac

cd "$(dirname "$0")/../.."
unset DB DB_LOCAL DB_TEST DB_NAME_LOCAL DB_NAME_TEST MAKEFLAGS MFLAGS GNUMAKEFLAGS MAKEFILES
go run ./cmd/ db-slot require-owner >&2
slot_env=$(go run ./cmd/ db-slot env)
eval "$slot_env"
slot_number=${APP_PROJECT#gobp-wt-}
case "$slot_number" in ''|*[!0123456789]*) slot_number= ;; *) ;; esac
if [ "$GOBP_GIT_CONTEXT" != linked-worktree ] || [ -z "$slot_number" ]; then
  printf '%s\n' '動作確認には DB スロットを取得した worktree が必要です。' >&2
  exit 1
fi

local_http() {
  curl -q --noproxy '*' --globoff --proto '=http' --max-time 15 --silent --show-error "$@"
}

unset DOCKER_HOST DOCKER_CONTEXT DOCKER_TLS_VERIFY DOCKER_CERT_PATH
docker_endpoint=$(docker context inspect --format '{{.Endpoints.docker.Host}}')
case "$docker_endpoint" in
  unix:///*) export DOCKER_HOST="$docker_endpoint" ;;
  *) printf '%s\n' 'ローカルの Unix ソケットを使う Docker コンテキストが必要です。' >&2; exit 1 ;;
esac

case "$operation" in
  start) exec make serve INFRA_NO_RECREATE=--no-recreate ;;
  stop) exec make ai-serve-stop ;;
  ps) exec docker ps --all --filter "label=com.docker.compose.project=$APP_PROJECT" ;;
  port) exec docker port "$APP_PROJECT-api_server-1" ;;
  logs) exec docker logs --tail 100 "$APP_PROJECT-api_server-1" ;;
  *) ;;
esac

api_port=$(docker inspect --format '{{(index (index .NetworkSettings.Ports "8080/tcp") 0).HostPort}}' "$APP_PROJECT-api_server-1")
case "$api_port" in ''|*[!0123456789]*) exit 1 ;; *) ;; esac
request_url="http://127.0.0.1:$api_port$1"
trace_id=$(openssl rand -hex 16)
parent_id=$(openssl rand -hex 8)
subject=${2-}
if [ "$operation" = head ]; then
  response_option=--head
else
  response_option=--include
fi
set -- "$response_option" --header "traceparent: 00-$trace_id-$parent_id-01" --url "$request_url"
printf 'trace_id=%s\n' "$trace_id" >&2
if [ -n "$subject" ]; then
  case "$AUTH_ISSUER" in
    http://localhost:*/default) ;;
    *) printf '%s\n' 'worktree のモック認証 issuer を確認できません。' >&2; exit 1 ;;
  esac
  auth_port=${AUTH_ISSUER#http://localhost:}
  auth_port=${auth_port%/default}
  case "$auth_port" in ''|*[!0123456789]*) exit 1 ;; *) ;; esac
  response=$(local_http --fail --header "Host: localhost:$auth_port" \
    --data 'grant_type=password' --data 'client_id=go-boilerplate-client' \
    --data 'password=unused' --data-urlencode "username=$subject" \
    --url "http://127.0.0.1:$auth_port/default/token")
  token=$(printf '%s' "$response" | jq -er '.access_token | strings | select(length > 0)')
  printf 'Authorization: Bearer %s\n' "$token" | local_http --header @- "$@"
else
  local_http "$@"
fi

if [ "$operation" = get-trace ]; then
  printf '\n--- Tempo trace %s ---\n' "$trace_id"
  local_http --fail --retry 5 --retry-all-errors --retry-delay 1 --retry-max-time 20 \
    --url "http://127.0.0.1:3200/api/traces/$trace_id"
fi
