#!/usr/bin/env bash
# Этап 4: запрещаем НУЖНОЕ легитимное правило order -> rabbit и смотрим на ошибки.
source "$(dirname "$0")/lib.sh"

step "Пересоздаём order без правил order->rabbit-* (FW_DISABLE_RULES=order->rabbit)"
FW_DISABLE_RULES='order->rabbit' docker compose up -d --no-deps order
sleep 4
docker compose logs --since 10s order | grep firewall || true

step "Пробуем оформить заказ — ожидаем ошибку 503 (брокер недоступен, заказ откатан)"
new_order 1 1 55.7520 37.5990

step "Логи order-service"
docker compose logs --since 30s order | grep -Ei 'rabbit|publish' | tail -n 8

step "Healthcheck order-service"
docker compose exec -T order sh -c "wget -qO- http://127.0.0.1:8080/healthz || echo healthcheck FAILED: HTTP 503"
echo; echo "Вернуть правило: make fw-restore"
