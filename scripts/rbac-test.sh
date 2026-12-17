#!/usr/bin/env bash
# Этап 7: RBAC — пользователи, роли, права и их проверка.
source "$(dirname "$0")/lib.sh"
tokens
J=(-H 'Content-Type: application/json')
S=$(date +%s | tail -c 5)   # суффикс, чтобы скрипт можно было запускать много раз
code() { curl -s -o /dev/null -w '%{http_code}' "$@"; }
expect() { # $1 ожидаемый код, $2 описание, остальное — curl
  local want=$1 what=$2; shift 2
  local got; got=$(code "$@")
  [ "$got" = "$want" ] && ok "$(printf '%-3s %s' "$got" "$what")" || fail "ожидали $want, получили $got: $what"
}

step "Роли и их права (администратор платформы)"
curl -s "$API/admin/roles" -H "Authorization: Bearer $ADMIN" | jq -r '.[] | "  \(.name) [\(if .is_builtin then "встроенная" else "своя" end)]: \(.permissions | join(", "))"'

step "Администратор создаёт флориста для магазина «Флора Сокол»"
curl -s -X POST "$API/admin/users" -H "Authorization: Bearer $ADMIN" "${J[@]}" \
  -d "{\"username\":\"florist_$S\",\"password\":\"florist-pass-$S\",\"role\":\"florist\",\"shop_id\":2}" | jq -c '{id, username, role, shop_id, permissions}'
F=$(login "florist_$S" "florist-pass-$S")

step "Права флориста: заказы — можно, менять каталог — нельзя"
expect 200 "флорист читает заказы своего магазина"           "$API/my/orders" -H "Authorization: Bearer $F"
expect 200 "флорист читает каталог своего магазина"          "$API/my/bouquets" -H "Authorization: Bearer $F"
expect 403 "флорист пытается добавить букет (нет bouquets:write)" -X POST "$API/my/bouquets" -H "Authorization: Bearer $F" "${J[@]}" -d '{"name":"x","price_rub":100}'
expect 403 "флорист пытается открыть список пользователей"    "$API/admin/users" -H "Authorization: Bearer $F"

step "Владелец магазина управляет только своими флористами"
expect 201 "владелец Арбата создаёт флориста"                 -X POST "$API/admin/users" -H "Authorization: Bearer $ARBAT" "${J[@]}" -d "{\"username\":\"arbat_helper_$S\",\"password\":\"helper-pass-$S\",\"role\":\"florist\"}"
expect 403 "владелец Арбата пытается создать владельца"        -X POST "$API/admin/users" -H "Authorization: Bearer $ARBAT" "${J[@]}" -d "{\"username\":\"evil_$S\",\"password\":\"evil-pass-$S\",\"role\":\"shop_owner\",\"shop_id\":2}"
echo "  Пользователи, которых видит владелец Арбата:"
curl -s "$API/admin/users" -H "Authorization: Bearer $ARBAT" | jq -r '.[] | "    \(.id) \(.username) (\(.role), магазин \(.shop_id))"'

step "Администратор создаёт новую роль «auditor» (только чтение заказов) и пользователя с ней"
curl -s -o /dev/null -X POST "$API/admin/roles" -H "Authorization: Bearer $ADMIN" "${J[@]}" \
  -d '{"name":"auditor","description":"Аудитор: только просмотр заказов","needs_shop":true,"permissions":["shop:read","orders:read"]}'
curl -s -X POST "$API/admin/users" -H "Authorization: Bearer $ADMIN" "${J[@]}" \
  -d "{\"username\":\"auditor_$S\",\"password\":\"auditor-pass-$S\",\"role\":\"auditor\",\"shop_id\":1}" | jq -c '{username, role, permissions}'
AU=$(login "auditor_$S" "auditor-pass-$S")
expect 200 "аудитор читает заказы"                            "$API/my/orders" -H "Authorization: Bearer $AU"
expect 403 "аудитор читает уведомления (права пока нет)"      "$API/my/notifications" -H "Authorization: Bearer $AU"

step "Администратор выдаёт роли auditor право notifications:read — действует сразу"
curl -s -o /dev/null -X PUT "$API/admin/roles/auditor/permissions" -H "Authorization: Bearer $ADMIN" "${J[@]}" \
  -d '{"permissions":["shop:read","orders:read","notifications:read"]}'
expect 200 "аудитор читает уведомления"                       "$API/my/notifications" -H "Authorization: Bearer $AU"
curl -s -o /dev/null -X PUT "$API/admin/roles/auditor/permissions" -H "Authorization: Bearer $ADMIN" "${J[@]}" \
  -d '{"permissions":["shop:read","orders:read"]}'

step "Блокировка пользователя мгновенно отзывает его сессии"
FID=$(curl -s "$API/admin/users" -H "Authorization: Bearer $ADMIN" | jq -r ".[] | select(.username==\"florist_$S\") | .id")
curl -s -X PATCH "$API/admin/users/$FID" -H "Authorization: Bearer $ADMIN" "${J[@]}" -d '{"is_active":false}' | jq -c '{username, is_active}'
expect 401 "заблокированный флорист со старым токеном"        "$API/my/orders" -H "Authorization: Bearer $F"

step "Защита от перебора пароля: после 5 неудач вход блокируется на 15 минут"
for i in 1 2 3 4 5 6; do
  printf '%s ' "$(code -X POST "$API/auth/login" "${J[@]}" -d "{\"username\":\"auditor_$S\",\"password\":\"wrong-$i\"}")"
done; echo
