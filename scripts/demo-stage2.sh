#!/usr/bin/env bash
# Этап 2: hello-world каждого сервиса, отдельные контейнеры, поднятые БД/кеш/брокер.
source "$(dirname "$0")/lib.sh"

step "Все контейнеры системы (каждый микросервис — отдельный контейнер)"
run docker compose ps --format 'table {{.Service}}\t{{.Image}}\t{{.Status}}'

step "Hello-world: gateway опрашивает /hello всех микросервисов"
req "$API/hello" | pp

step "Hello-world каждого сервиса напрямую (изнутри gateway — снаружи они недоступны)"
for s in catalog order notification; do
  run docker compose exec -T gateway wget -qO- "http://$s:8080/hello"; echo
done

step "БД, кеш и брокер установлены и отвечают"
psql_app -c "select version();"
run redis_cli PING
run docker compose exec -T rabbit-1 rabbitmq-diagnostics -q status | head -n 5
