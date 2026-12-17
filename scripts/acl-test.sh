#!/usr/bin/env bash
# Этап 7: ACL по IP-адресам.
#   ACL_DENY_CIDRS    — запросы с этих адресов не обрабатываются (по умолчанию 172.30.1.66 — «злоумышленник»);
#   ADMIN_ALLOW_CIDRS — /api/admin доступен только с этих адресов (по умолчанию 172.30.1.1 — этот ноутбук).
# Внешних клиентов изображают контейнеры curl с заданными IP в сети edge.
source "$(dirname "$0")/lib.sh"
tokens

step "Настройки ACL в gateway"
docker compose exec -T gateway-1 env | grep -E "ACL_DENY_CIDRS|ADMIN_ALLOW_CIDRS"

step "Публичный API"
printf '  ноутбук          172.30.1.1   → %s\n' "$(curl -s -o /dev/null -w '%{http_code}' "$API/shops/1/bouquets")"
printf '  внешний клиент   172.30.1.78  → %s\n' "$(ext_curl 78 https://waf:8443/api/shops/1/bouquets)"
printf '  адрес из deny    172.30.1.66  → %s (ожидаем 403)\n' "$(ext_curl 66 https://waf:8443/api/shops/1/bouquets)"

step "Административный API (токен администратора один и тот же)"
printf '  ноутбук          172.30.1.1   → %s\n' "$(curl -s -o /dev/null -w '%{http_code}' "$API/admin/roles" -H "Authorization: Bearer $ADMIN")"
printf '  внешний клиент   172.30.1.78  → %s (ожидаем 403: сеть не в ADMIN_ALLOW_CIDRS)\n' \
  "$(ext_curl 78 https://waf:8443/api/admin/roles -H "Authorization: Bearer $ADMIN")"

step "Записи об отказах в журнале gateway"
docker compose logs --since 1m gateway-1 gateway-2 gateway-3 2>/dev/null | grep -E 'status=403' | tail -n 4 || true
step "Счётчик отказов ACL (метрика flowers_acl_denied_total)"
for g in gateway-1 gateway-2 gateway-3; do docker compose exec -T "$g" wget -qO- http://127.0.0.1:8080/metrics | grep '^flowers_acl_denied_total' | sed "s/^/  $g: /" || true; done
