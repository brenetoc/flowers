#!/usr/bin/env bash
# Этап 5: полный сценарий «бэкап → авария данных → восстановление».
source "$(dirname "$0")/lib.sh"
step "Сейчас в БД"
psql_app -c 'select count(*) orders from orders;'
"$(dirname "$0")/backup.sh"
step "АВАРИЯ ДАННЫХ: кто-то удалил все заказы"
psql_app -c 'DELETE FROM notifications; DELETE FROM orders;'
psql_app -c 'select count(*) orders from orders;'
"$(dirname "$0")/restore.sh"
