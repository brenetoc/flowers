#!/usr/bin/env bash
# Этап 5: восстановление БД из бэкапа. Использование: scripts/restore.sh [файл] (по умолчанию — последний).
source "$(dirname "$0")/lib.sh"
FILE=${1:-$(ls -1t backups/*.dump 2>/dev/null | head -n1)}
[ -f "$FILE" ] || { fail "Бэкап не найден. Сначала: make backup"; exit 1; }
step "Восстанавливаем из $FILE"
docker compose exec -T -e PGPASSWORD="$PG_ADMIN_PASSWORD" "$(pg_node)" \
  pg_restore -h pgpool -U postgres -d flowers --clean --if-exists --single-transaction < "$FILE"
psql_app -c 'select (select count(*) from shops) shops, (select count(*) from bouquets) bouquets, (select count(*) from orders) orders;'
step "Сбрасываем кеш, чтобы не отдавать данные, которых больше нет"
redis_cli FLUSHALL
