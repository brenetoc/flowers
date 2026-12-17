#!/usr/bin/env bash
# Этап 5: отказоустойчивость брокера — аварийно останавливаем ноду RabbitMQ.
source "$(dirname "$0")/lib.sh"
VICTIM=${1:-rabbit-1}

"$(dirname "$0")/mq-status.sh"

step "Останавливаем сервис уведомлений, чтобы сообщения копились в очереди"
run docker compose stop notification
new_order 1 1 55.7520 37.5990
new_order 1 1 55.7520 37.5990
docker compose exec -T "$VICTIM" rabbitmqctl -q list_queues name messages

step "АВАРИЯ: SIGKILL для $VICTIM"
run docker compose kill -s SIGKILL "$VICTIM"
sleep 3

step "Заказы продолжают оформляться (order-service переподключился к другой ноде)"
start=$(date +%s)
until out=$(new_order 1 1 55.7520 37.5990) && echo "$out" | grep -q 'HTTP 201'; do sleep 2; done
ok "Публикация работает через $(( $(date +%s) - start )) с"
docker compose logs --since 30s order | grep -i rabbit | tail -n 4

step "Сообщения не потерялись: очередь на оставшихся нодах"
docker compose exec -T "$(mq_node)" rabbitmqctl -q list_queues name messages leader

step "Запускаем notification — он вычитывает все накопленные сообщения"
run docker compose start notification; sleep 6
docker compose logs --since 10s notification | grep NOTIFY || true
docker compose exec -T "$(mq_node)" rabbitmqctl -q list_queues name messages

step "Возвращаем $VICTIM в кластер"
run docker compose start "$VICTIM"; sleep 20
"$(dirname "$0")/mq-status.sh"
