#!/usr/bin/env bash
# Этап 3: работа с БД (insert/select/update/delete), кешем (Redis) и брокером (RabbitMQ).
source "$(dirname "$0")/lib.sh"
tokens
AUTH=(-H "Authorization: Bearer $ARBAT" -H 'Content-Type: application/json')

step "Схема БД: таблицы"
psql_app -c '\dt'

step "Поиск ближайших магазинов (Redis GEO). Точка — центр Москвы"
req "$API/shops/nearby?lat=55.7520&lon=37.5990" -D - -o /tmp/nearby.json | grep -i 'x-geo-source\|HTTP/'; pp </tmp/nearby.json

step "Redis: содержимое GEO-индекса"
redis_cli GEOPOS geo:shops 1 2 3 4

step "INSERT: магазин «Цветы на Арбате» добавляет букет"
created=$(curl -sS -X POST "$API/my/bouquets" "${AUTH[@]}" -d '{"name":"Демо-букет","description":"для защиты","price_rub":1999}')
echo "$created" | pp
BID=$(echo "$created" | sed -E 's/.*"id":([0-9]+).*/\1/')

step "SELECT + кеш: первый запрос — MISS (из БД), второй — HIT (из Redis)"
curl -sS -o /dev/null -D - "$API/shops/1/bouquets" | grep -i x-cache
curl -sS -o /dev/null -D - "$API/shops/1/bouquets" | grep -i x-cache
redis_cli TTL bouquets:shop:1

step "UPDATE: меняем цену → кеш инвалидируется → снова MISS"
req -X PUT "$API/my/bouquets/$BID" "${AUTH[@]}" -d '{"name":"Демо-букет","description":"подешевел","price_rub":1499,"in_stock":true}' | pp
curl -sS -o /dev/null -D - "$API/shops/1/bouquets" | grep -i x-cache

step "DELETE: удаляем букет"
req -X DELETE "$API/my/bouquets/$BID" -H "Authorization: Bearer $ARBAT"
psql_app -c "select count(*) as still_exists from bouquets where id=$BID;"

step "Брокер: оформляем заказ (order-service публикует order.created)"
out=$(new_order 1 1 55.7520 37.5990); echo "$out"
CODE=$(echo "$out" | sed -nE 's/.*"tracking_code":"([A-Z0-9]+)".*/\1/p')
OID=$(echo "$out" | sed -nE 's/.*"id":([0-9]+).*/\1/p')
sleep 1
step "notification-service получил событие и записал уведомление"
psql_app -c "select id, event_type, recipient, message from notifications where order_id=$OID;"
docker compose logs --since 30s notification | grep NOTIFY || true

step "Магазин меняет статус: new → assembling (публикуется order.status_changed)"
req -X PATCH "$API/my/orders/$OID/status" "${AUTH[@]}" -d '{"status":"assembling"}' | pp
sleep 1
psql_app -c "select event_type, recipient, message from notifications where order_id=$OID order by id;"

step "Покупатель отслеживает заказ по коду $CODE"
req "$API/orders/track/$CODE" | pp

step "Очередь в RabbitMQ"
docker compose exec -T rabbit-1 rabbitmqctl -q list_queues name type messages consumers

echo; echo "Сохраните для других демо: ORDER_ID=$OID TRACKING=$CODE"
