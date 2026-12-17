#!/usr/bin/env bash
source "$(dirname "$0")/lib.sh"
N=$(mq_node)
step "Состояние кластера RabbitMQ (через $N)"
docker compose exec -T "$N" rabbitmqctl -q cluster_status | sed -n '/Disk Nodes/,/Network Partitions/p'
step "Quorum-очередь notifications.q: лидер и реплики"
docker compose exec -T "$N" rabbitmq-queues -q quorum_status notifications.q || true
step "Очереди"
docker compose exec -T "$N" rabbitmqctl -q list_queues name type messages consumers leader members
