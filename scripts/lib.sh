#!/usr/bin/env bash
# Общие функции для демо-скриптов.
set -euo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")/.."
[ -f .env ] || { echo "Нет файла .env — выполните: cp .env.example .env"; exit 1; }
set -a; . ./.env; set +a

API=${API:-https://localhost:8443/api}
# Все вызовы curl доверяют нашему учебному CA (этап 7: весь входящий трафик — по TLS).
export CURL_CA_BUNDLE="$PWD/pki/out/ca.crt"
[ -f "$CURL_CA_BUNDLE" ] || { echo "Нет pki/out/ca.crt — выполните: make pki"; exit 1; }

# Вход пользователя: печатает токен сессии. $1 — логин, $2 — пароль (по умолчанию DEMO_PASSWORD).
login() {
  curl -sS -X POST "$API/auth/login" -H 'Content-Type: application/json' \
    -d "{\"username\":\"$1\",\"password\":\"${2:-$DEMO_PASSWORD}\"}" | jq -r '.token // empty'
}

# Токены демо-пользователей: ARBAT — владелец «Цветы на Арбате», SOKOL — владелец «Флора Сокол»,
# FLORIST — флорист Арбата, ADMIN — администратор платформы.
tokens() {
  ARBAT=$(login arbat_owner); SOKOL=$(login sokol_owner); FLORIST=$(login arbat_florist)
  ADMIN=$(login admin "$ADMIN_PASSWORD")
  [ -n "$ARBAT" ] && [ -n "$ADMIN" ] || { echo "Не удалось войти: проверьте DEMO_PASSWORD/ADMIN_PASSWORD в .env"; exit 1; }
}

# Запуск curl из отдельного контейнера в сети edge с заданным IP — «внешний клиент» для проверок ACL и WAF.
# $1 — последний октет IP (172.30.1.X), остальное — аргументы curl.
ext_curl() {
  local ip=$1; shift
  docker run --rm --network flowers_edge --ip "172.30.1.$ip" \
    -v "$PWD/pki/out/ca.crt:/ca.crt:ro" curlimages/curl:8.11.1 \
    -sS --cacert /ca.crt -o /dev/null -w '%{http_code}' "$@" 2>/dev/null || echo "ERR"
}

c_blue=$'\033[1;34m'; c_green=$'\033[1;32m'; c_red=$'\033[1;31m'; c_off=$'\033[0m'

step() { echo; echo "${c_blue}==> $*${c_off}"; }
ok()   { echo "${c_green}✔ $*${c_off}"; }
fail() { echo "${c_red}✘ $*${c_off}"; }

# Красивый JSON, если установлен jq.
pp() { while IFS= read -r l; do printf "%s" "$l" | jq . 2>/dev/null || printf "%s\n" "$l"; done; }

# Завтрашняя дата (GNU date на Linux, BSD date на macOS).
tomorrow() { date -d tomorrow +%F 2>/dev/null || date -v+1d +%F; }

# Показать команду и выполнить её.
run() { echo "\$ $*"; "$@"; }

# curl, который печатает тело и HTTP-код.
req() { curl -sS -w '\n[HTTP %{http_code}]\n' "$@"; }

# Имя работающей ноды postgres (для запуска psql/pg_dump внутри неё).
pg_node() {
  for n in pg-0 pg-1; do
    if docker compose ps --status running --services 2>/dev/null | grep -qx "$n"; then echo "$n"; return; fi
  done
  echo "Нет работающих нод postgres" >&2; exit 1
}

# SQL через pgpool от имени пользователя приложения.
psql_app() {
  docker compose exec -T -e PGPASSWORD="$PG_PASSWORD" "$(pg_node)" \
    psql -h pgpool -U "$PG_USER" -d flowers "$@"
}

redis_cli() { docker compose exec -T redis redis-cli -a "$REDIS_PASSWORD" --no-auth-warning "$@"; }

new_order() { # $1 = shop_id, $2 = bouquet_id, $3 = lat, $4 = lon
  curl -sS -w '\n[HTTP %{http_code}]\n' -X POST "$API/orders" -H 'Content-Type: application/json' -d @- <<JSON
{"shop_id":$1,"bouquet_id":$2,"customer_name":"Демо Покупатель","customer_phone":"+79990001122",
 "address":"Москва, демо-адрес","lat":$3,"lon":$4,"delivery_date":"$(tomorrow)","delivery_slot":"15-18"}
JSON
}

# Роль ноды postgres: primary / standby / down.
pg_role() {
  local r
  r=$(docker compose exec -T -e PGPASSWORD="$PG_ADMIN_PASSWORD" "$1" \
      psql -h 127.0.0.1 -U postgres -tAc 'select pg_is_in_recovery()' 2>/dev/null | tr -d '[:space:]') || true
  case "$r" in f) echo primary ;; t) echo standby ;; *) echo down ;; esac
}

# Любая работающая нода RabbitMQ.
mq_node() {
  for n in rabbit-1 rabbit-2 rabbit-3; do
    if docker compose ps --status running --services 2>/dev/null | grep -qx "$n"; then echo "$n"; return; fi
  done
  echo "Нет работающих нод RabbitMQ" >&2; exit 1
}
