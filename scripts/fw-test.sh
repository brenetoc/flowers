#!/usr/bin/env bash
# Этап 4: разрешённые пакеты проходят, запрещённые — нет.
source "$(dirname "$0")/lib.sh"
pass=0; bad=0

probe() { # $1=ожидание(allow|deny) $2=контейнер $3=хост $4=порт $5=пояснение
  local expect=$1 from=$2 host=$3 port=$4 why=$5 res
  if [ "$from" = waf ]; then
    docker compose exec -T waf sh -c "nc -z -w 3 $host $port 2>/dev/null || curl -s -m 3 -o /dev/null http://$host:$port/" >/dev/null 2>&1 && res=allow || res=deny
  else
    docker compose exec -T "$from" nc -z -w 3 "$host" "$port" >/dev/null 2>&1 && res=allow || res=deny
  fi
  if [ "$res" = "$expect" ]; then ok "$(printf '%-6s %-13s -> %-10s :%-5s %s' "$res" "$from" "$host" "$port" "$why")"; pass=$((pass+1))
  else fail "$(printf 'ОЖИДАЛОСЬ %s, ПОЛУЧЕНО %s: %s -> %s:%s' "$expect" "$res" "$from" "$host" "$port")"; bad=$((bad+1)); fi
}

step "Разрешённые соединения"
probe allow gateway-1    haproxy      8081  "каталог через балансировщик"
probe allow gateway-1    order        8080  "API заказов"
probe allow gateway-1    auth         8080  "проверка сессии"
probe allow order        haproxy      8081  "проверка букета через балансировщик"
probe allow catalog-1    pgpool       5432  "БД"
probe allow catalog-1    redis        6379  "кеш"
probe allow auth         redis        6379  "сессии"
probe allow order        rabbit-1     5672  "брокер"
probe allow notification rabbit-2     5672  "брокер"

step "Запрещённые соединения"
probe deny  gateway-1    catalog-1    8080  "в обход балансировщика: catalog принимает только от HAProxy (файрвол)"
probe deny  notification redis        6379  "одна сеть data, но правило не разрешает (файрвол)"
probe deny  catalog-1    order        8080  "одна сеть app, но order принимает только от gateway (файрвол)"
probe deny  catalog-1    auth         8080  "auth принимает только от gateway (файрвол)"
probe deny  catalog-1    rabbit-1     5672  "catalog не подключён к сети mq (сегментация)"
probe deny  gateway-1    pgpool       5432  "gateway не в сети data (сегментация)"
probe deny  waf          gateway-1    8080  "WAF видит только HAProxy (сегментация)"
probe deny  waf          redis        6379  "WAF не в сети data (сегментация)"
probe deny  order        1.1.1.1      443   "выход в интернет из internal-сетей закрыт"

echo; echo "Итого: совпало $pass, расхождений $bad"
step "Счётчики отброшенных пакетов (default-deny) в notification"
docker compose exec -T notification sh -c 'iptables -L OUTPUT -n -v 2>/dev/null || iptables-legacy -L OUTPUT -n -v' | grep -E 'pkts|default-deny|redis' || true
