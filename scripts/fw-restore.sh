#!/usr/bin/env bash
source "$(dirname "$0")/lib.sh"
step "Пересоздаём order с полным набором правил"
FW_DISABLE_RULES= docker compose up -d --no-deps --force-recreate order
sleep 5
new_order 1 1 55.7520 37.5990
