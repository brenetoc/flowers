#!/usr/bin/env bash
# Этап 6: состояние реплик за HAProxy и сколько запросов обработала каждая.
source "$(dirname "$0")/lib.sh"
step "HAProxy: реплики и счётчики запросов (полная страница: http://localhost:8404/stats)"
curl -s 'http://127.0.0.1:8404/stats;csv' | awk -F, '
  NR==1 { next }
  $1 ~ /^be_/ && $2 != "BACKEND" { printf "  %-12s %-10s статус=%-5s активных=%-3s всего_запросов=%s\n", $1, $2, $18, $5, $8 }'
