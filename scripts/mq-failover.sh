#!/usr/bin/env bash
# Этап 5: отказоустойчивость брокера — аварийно останавливаем ноду RabbitMQ.
source "$(dirname "$0")/lib.sh"
step "Подготовка: все три ноды брокера и notification запущены"
docker compose up -d --wait rabbit-1 rabbit-2 rabbit-3 notification

# По умолчанию «убиваем» текущего лидера quorum-очереди — так видно перевыборы Raft.
LEADER=$(docker compose exec -T rabbit-1 rabbitmqctl -q --no-table-headers list_queues name leader | tr -d '\r' | awk '$1=="notifications.q"{print $2}')
VICTIM=${1:-${LEADER#rabbit@}}
VICTIM=${VICTIM:-rabbit-1}

echo "Лидер очереди: ${LEADER:-не определён}, будем останавливать: $VICTIM"
"$(dirname "$0")/mq-status.sh"

step "Останавливаем сервис уведомлений, чтобы сообщения копились в очереди"
run docker compose stop notification
new_order 1 1 55.7520 37.5990
new_order 1 1 55.7520 37.5990
sleep 6   # счётчики сообщений в rabbitmqctl обновляются раз в ~5 с
docker compose exec -T "$(mq_node)" rabbitmqctl -q list_queues name messages leader

step "АВАРИЯ: SIGKILL для $VICTIM (лидер очереди)"
run docker compose kill -s SIGKILL "$VICTIM"
sleep 3

step "Заказы продолжают оформляться (order-service переподключился к другой ноде)"
start=$(date +%s)
until out=$(new_order 1 1 55.7520 37.5990) && echo "$out" | grep -q 'HTTP 201'; do sleep 2; done
ok "Публикация работает через $(( $(date +%s) - start )) с"
docker compose logs --since 30s order | grep -i rabbit | tail -n 4

step "Сообщения не потерялись: очередь на оставшихся нодах, выбран новый лидер"
sleep 6
docker compose exec -T "$(mq_node)" rabbitmqctl -q list_queues name messages leader

step "Запускаем notification — он вычитывает все накопленные сообщения"
# --no-deps: не поднимать вместе с notification упавшую ноду брокера
run docker compose up -d --no-deps notification; sleep 6
docker compose logs --since 10s notification | grep NOTIFY || true
docker compose exec -T "$(mq_node)" rabbitmqctl -q list_queues name messages

step "Возвращаем $VICTIM в кластер"
run docker compose start "$VICTIM"; sleep 20
"$(dirname "$0")/mq-status.sh"
