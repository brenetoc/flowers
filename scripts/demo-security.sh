#!/usr/bin/env bash
# Проверки безопасности API: аутентификация, изоляция магазинов (IDOR), валидация.
source "$(dirname "$0")/lib.sh"
tokens

step "Создаём заказ в магазине 1 (Арбат)"
out=$(new_order 1 1 55.7520 37.5990); echo "$out"
OID=$(echo "$out" | sed -nE 's/.*"id":([0-9]+).*/\1/p')

step "TS-3: кабинет без токена → 401"
req "$API/my/orders"
step "TS-3: неверный токен → 401"
req "$API/my/orders" -H 'Authorization: Bearer hacker'

step "TS-1: магазин 2 (Сокол) видит только свои заказы — заказа #$OID в списке нет"
curl -sS "$API/my/orders" -H "Authorization: Bearer $SOKOL" | grep -o "\"id\":$OID," && fail "чужой заказ виден!" || ok "чужого заказа нет"

step "TS-2 (IDOR): магазин 2 пытается сменить статус заказа магазина 1 → 404"
req -X PATCH "$API/my/orders/$OID/status" -H "Authorization: Bearer $SOKOL" -H 'Content-Type: application/json' -d '{"status":"cancelled"}'

step "TS-4: подделка заголовка X-Shop-ID клиентом — gateway его вырезает → 401"
req "$API/my/orders" -H 'X-Shop-ID: 1'

step "TS-4: прямой запрос в order-service в обход gateway (из контейнера catalog-1) — режет файрвол"
docker compose exec -T catalog-1 sh -c 'wget -qO- -T 3 --header "X-Shop-ID: 1" http://order:8080/my/orders' \
  && fail "дошло!" || ok "соединение заблокировано"

step "Внутренние эндпоинты не публикуются наружу: /api/internal/... → 404"
req "$API/internal/verify?token_hash=00"

step "T3-8: букет магазина 1 заказывают «в магазине 2» → 400"
new_order 2 1 55.7520 37.5990
step "T3-6: адрес за пределами радиуса доставки (Зеленоград) → 422"
new_order 1 1 55.9900 37.2100
step "Недопустимый переход статуса new → done → 409"
req -X PATCH "$API/my/orders/$OID/status" -H "Authorization: Bearer $ARBAT" -H 'Content-Type: application/json' -d '{"status":"done"}'
step "SQL-инъекция в коде отслеживания: её блокирует уже WAF (403); без WAF приложение вернуло бы 404 — запросы параметризованы"
req "$API/orders/track/'%20OR%201=1--"
