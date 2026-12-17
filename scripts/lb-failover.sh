#!/usr/bin/env bash
# Этап 6: отказ реплики под нагрузкой — HAProxy выводит её из балансировки, пользователи ошибок не видят.
source "$(dirname "$0")/lib.sh"
mkdir -p loadtest/results && chmod 777 loadtest/results

step "Запускаем нагрузку в фоне (70 секунд)"
docker compose --profile tools run --rm k6 run /scripts/load.js > /tmp/flowers_k6.log 2>&1 &
K6=$!
sleep 25
"$(dirname "$0")/lb-status.sh"

step "АВАРИЯ под нагрузкой: останавливаем gateway-2 и catalog-2"
run docker compose kill -s SIGKILL gateway-2 catalog-2
sleep 6
"$(dirname "$0")/lb-status.sh"

sleep 10
step "Возвращаем реплики"
run docker compose start gateway-2 catalog-2
sleep 10
"$(dirname "$0")/lb-status.sh"

step "Ждём окончания нагрузки и смотрим результат k6"
wait $K6 || true
grep -E "checks|http_req_failed|http_req_duration|✓|✗|THRESHOLDS|thresholds" /tmp/flowers_k6.log | tail -n 20
