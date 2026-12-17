#!/usr/bin/env bash
# Этап 5: резервная копия БД (логический дамп pg_dump в custom-формате).
# Выполняется от суперпользователя postgres, чтобы при восстановлении сохранились владельцы и права.
source "$(dirname "$0")/lib.sh"
mkdir -p backups
FILE="backups/flowers_$(date +%Y%m%d_%H%M%S).dump"
step "pg_dump через pgpool → $FILE"
docker compose exec -T -e PGPASSWORD="$PG_ADMIN_PASSWORD" "$(pg_node)" \
  pg_dump -h pgpool -U postgres -d flowers -Fc > "$FILE"
ls -lh "$FILE"
step "Содержимое бэкапа (оглавление)"
docker compose exec -T "$(pg_node)" pg_restore -l < "$FILE" | grep -E 'TABLE DATA' || true
# Храним 7 последних копий
ls -1t backups/*.dump 2>/dev/null | tail -n +8 | xargs -r rm -f
