#!/usr/bin/env bash
# Этап 5: отказоустойчивость СУБД — аварийно «убиваем» primary и смотрим переключение на standby.
source "$(dirname "$0")/lib.sh"

"$(dirname "$0")/pg-status.sh"

PRIMARY=""; for n in pg-0 pg-1; do [ "$(pg_role "$n")" = primary ] && PRIMARY=$n; done
[ -n "$PRIMARY" ] || { fail "primary не найден"; exit 1; }

step "Заказ до аварии (пишется в primary = $PRIMARY)"
new_order 1 1 55.7520 37.5990
BEFORE=$(psql_app -tAc 'select count(*) from orders')
echo "Заказов в БД: $BEFORE"

step "АВАРИЯ: docker kill (SIGKILL — некорректное завершение) для $PRIMARY"
run docker compose kill -s SIGKILL "$PRIMARY"
start=$(date +%s)

step "Пытаемся оформлять заказы, пока система не восстановится"
until out=$(new_order 1 1 55.7520 37.5990) && echo "$out" | grep -q 'HTTP 201'; do
  printf '  %3ss: %s\n' "$(( $(date +%s) - start ))" "$(echo "$out" | head -n1 | cut -c1-90)"
  sleep 2
done
ok "Запись снова работает через $(( $(date +%s) - start )) с после аварии (RTO)"

step "Данные на месте: заказов было $BEFORE, сейчас"
psql_app -tAc 'select count(*) from orders'
"$(dirname "$0")/pg-status.sh" || true

step "Возвращаем упавшую ноду: она должна вернуться как standby"
run docker compose start "$PRIMARY"
echo "Ждём 30 секунд, пока нода догонит новый primary..."; sleep 30
for n in pg-0 pg-1; do printf '%-5s %s\n' "$n" "$(pg_role "$n")"; done

step "Возвращаем ноду в пул pgpool (плановое обслуживание: перезапуск pgpool)"
run docker compose restart pgpool
until [ "$(docker inspect -f '{{.State.Health.Status}}' "$(docker compose ps -q pgpool)")" = healthy ]; do sleep 2; done
sleep 3
"$(dirname "$0")/pg-status.sh" || true

step "Проверка: заказы оформляются"
new_order 1 1 55.7520 37.5990
