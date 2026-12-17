#!/usr/bin/env bash
# Этап 8: процедура проверки правил WAF. Атаки идут из отдельного контейнера («внешний клиент»).
source "$(dirname "$0")/lib.sh"

attack() { # $1 IP-октет, $2 ожидаемый код, $3 описание, остальное — аргументы curl
  local ip=$1 want=$2 what=$3; shift 3
  local got; got=$(ext_curl "$ip" "$@")
  [ "$got" = "$want" ] && ok "$(printf '%-3s %s' "$got" "$what")" || fail "ожидали $want, получили $got: $what"
}
B=https://waf:8443

step "Контроль: обычные запросы проходят"
attack 77 200 "главная страница"                               "$B/"
attack 77 200 "API каталога"                                    "$B/api/shops/1/bouquets"

step "Правило: доступ к служебным файлам (id 10001)"
attack 77 403 "/.env"                                           "$B/.env"
attack 77 403 "/.git/config"                                    "$B/.git/config"
attack 77 403 "/backup.sql"                                     "$B/backup.sql"

step "Правило: сканеры уязвимостей по User-Agent (id 10002)"
attack 77 403 "User-Agent: sqlmap"                              -A "sqlmap/1.8.2#stable (https://sqlmap.org)" "$B/"
attack 77 403 "User-Agent: Nikto"                               -A "Mozilla/5.00 (Nikto/2.5.0)" "$B/"

step "Правило: тело запросов API только в JSON (id 10004)"
attack 77 415 "POST /api/orders с Content-Type: text/plain"     -X POST -H "Content-Type: text/plain" --data 'hello' "$B/api/orders"

step "OWASP CRS: SQL-инъекции и XSS"
attack 77 403 "SQL-инъекция в параметре"                        "$B/?id=1%27%20OR%20%271%27=%271"
attack 77 403 "SQL-инъекция UNION SELECT"                       "$B/?q=1%20UNION%20SELECT%20password%20FROM%20users--"
attack 77 403 "XSS в параметре"                                 "$B/?q=%3Cscript%3Ealert(1)%3C/script%3E"

step "Правило: не больше 10 запросов к API в минуту с одного адреса (клиент 172.30.1.79)"
docker run --rm --network flowers_edge --ip 172.30.1.79 -v "$PWD/pki/out/ca.crt:/ca.crt:ro" \
  --entrypoint sh curlimages/curl:8.11.1 -c '
    for i in $(seq 1 15); do
      printf "%s " "$(curl -s --cacert /ca.crt -o /dev/null -w "%{http_code}" https://waf:8443/api/shops/1/bouquets)"
    done; echo'
echo "  ожидаем: 10 × 200, затем 429"

step "Журнал WAF: сработавшие правила"
docker compose logs --no-color --since 2m waf 2>/dev/null \
  | grep -oE 'Access denied with code [0-9]+|\[id "[0-9]+"\]|\[msg "[^"]+"\]|limiting requests' \
  | paste -sd' ' | sed 's/Access denied/\n  Access denied/g; s/limiting requests/\n  limiting requests/g' | head -n 20
echo
