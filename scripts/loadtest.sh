#!/usr/bin/env bash
# Этап 6: нагрузочное тестирование k6 через полную цепочку WAF → HAProxy → реплики.
source "$(dirname "$0")/lib.sh"
mkdir -p loadtest/results && chmod 777 loadtest/results

counts() { curl -s 'http://127.0.0.1:8404/stats;csv' | awk -F, '$1 ~ /^be_/ && $2 != "BACKEND" {print $2, $8}' | sort; }
counts > /tmp/flowers_lb_before

step "Нагрузочный тест: 30 виртуальных пользователей, 70 секунд (k6)"
docker compose --profile tools run --rm k6 run --summary-export /scripts/results/summary.json /scripts/load.js

step "Как HAProxy распределил запросы за время теста"
counts > /tmp/flowers_lb_after
join /tmp/flowers_lb_before /tmp/flowers_lb_after | awk '{ printf "  %-10s +%d запросов\n", $1, $3 - $2 }'
echo
echo "Сводка сохранена в loadtest/results/summary.json"
