#!/usr/bin/env bash
# Этап 4: разрешённые пакеты проходят, запрещённые — нет.
source "$(dirname "$0")/lib.sh"
pass=0; bad=0

probe() { # $1=ожидание(allow|deny) $2=контейнер $3=хост $4=порт $5=пояснение
  local expect=$1 from=$2 host=$3 port=$4 why=$5 res
  if [ "$from" = frontend ]; then
    docker compose exec -T frontend sh -c "wget -q -T 3 -O /dev/null http://$host:$port/ 2>/dev/null || nc -z -w 3 $host $port" >/dev/null 2>&1 && res=allow || res=deny
  else
    docker compose exec -T "$from" nc -z -w 3 "$host" "$port" >/dev/null 2>&1 && res=allow || res=deny
  fi
  if [ "$res" = "$expect" ]; then ok "$(printf '%-6s %-13s -> %-10s :%-5s %s' "$res" "$from" "$host" "$port" "$why")"; pass=$((pass+1))
  else fail "$(printf 'ОЖИДАЛОСЬ %s, ПОЛУЧЕНО %s: %s -> %s:%s' "$expect" "$res" "$from" "$host" "$port")"; bad=$((bad+1)); fi
}

step "Разрешённые соединения"
probe allow gateway      catalog      8080 "API каталога"
probe allow gateway      order        8080 "API заказов"
probe allow order        catalog      8080 "проверка букета"
probe allow catalog      pgpool       5432 "БД"
probe allow catalog      redis        6379 "кеш"
probe allow order        rabbit-1     5672 "брокер"
probe allow notification rabbit-2     5672 "брокер"

step "Запрещённые соединения"
probe deny  notification redis        6379 "одна сеть data, но правило не разрешает (файрвол)"
probe deny  catalog      order        8080 "одна сеть app, но order принимает только от gateway"
probe deny  catalog      rabbit-1     5672 "catalog не подключён к сети mq (сегментация)"
probe deny  gateway      pgpool       5432 "gateway не в сети data (сегментация)"
probe deny  frontend     catalog      8080 "frontend видит только gateway (сегментация)"
probe deny  frontend     redis        6379 "frontend не в сети data"
probe deny  order        1.1.1.1      443  "выход в интернет из internal-сетей закрыт"

echo; echo "Итого: совпало $pass, расхождений $bad"
step "Счётчики отброшенных пакетов (default-deny) в notification"
docker compose exec -T notification sh -c 'iptables -L OUTPUT -n -v 2>/dev/null || iptables-legacy -L OUTPUT -n -v' | grep -E 'pkts|default-deny|redis' || true
