#!/usr/bin/env bash
# Этап 4: показать сегменты сети и ВСЕ правила файрвола.
source "$(dirname "$0")/lib.sh"

step "Сегменты сети (docker networks)"
for n in edge app data mq mgmt; do
  net="flowers_$n"
  subnet=$(docker network inspect "$net" -f '{{range .IPAM.Config}}{{.Subnet}}{{end}}')
  internal=$(docker network inspect "$net" -f '{{.Internal}}')
  members=$(docker network inspect "$net" -f '{{range .Containers}}{{.Name}}={{.IPv4Address}} {{end}}' | sed 's/flowers-//g; s/-1=/=/g')
  printf '%-5s %-15s internal=%-5s %s\n' "$n" "$subnet" "$internal" "$members"
done

for s in gateway-1 catalog-1 order notification auth; do
  f=${s%-[0-9]}
  step "Правила $s (файл deploy/firewall/$f.rules)"
  grep -v '^#' "deploy/firewall/$f.rules"
  echo "--- фактически применённые правила iptables в контейнере $s:"
  docker compose exec -T "$s" sh -c 'iptables -L -n -v --line-numbers 2>/dev/null || iptables-legacy -L -n -v --line-numbers' \
    | grep -v '^Chain FORWARD' | sed '/^$/d'
done
