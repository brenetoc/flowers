#!/bin/sh
# Точка входа Go-сервиса:
#   1) от root настраивает iptables внутри сетевого namespace контейнера
#      по файлу /fw/rules (default deny + явные разрешения);
#   2) сбрасывает привилегии и запускает сервис от пользователя app (uid 10001).
# Процесс сервиса не имеет CAP_NET_ADMIN, поэтому даже при взломе не сможет поменять правила.
set -eu

RULES=${FW_RULES:-/fw/rules}
DISABLED=${FW_DISABLE_RULES:-}   # префикс комментария правил, которые нужно «сломать» для демо

IPT=iptables
if ! $IPT -L -n >/dev/null 2>&1; then IPT=iptables-legacy; fi

if [ "${FW_ENABLED:-1}" = "1" ] && [ -f "$RULES" ]; then
  echo "[firewall] applying rules from $RULES using $IPT"
  $IPT -F INPUT
  $IPT -F OUTPUT
  $IPT -P INPUT DROP
  $IPT -P OUTPUT DROP

  # loopback: healthcheck и встроенный DNS Docker (127.0.0.11)
  $IPT -A INPUT  -i lo -j ACCEPT
  $IPT -A OUTPUT -o lo -j ACCEPT
  # ответы на уже разрешённые соединения
  $IPT -A INPUT  -m conntrack --ctstate ESTABLISHED,RELATED -j ACCEPT
  $IPT -A OUTPUT -m conntrack --ctstate ESTABLISHED,RELATED -j ACCEPT

  # Формат строки: <in|out> <tcp|udp> <ip или подсеть> <порт> <комментарий>
  grep -v '^[[:space:]]*#' "$RULES" | while read -r dir proto peer port comment; do
    [ -z "${dir:-}" ] && continue
    if [ -n "$DISABLED" ] && [ "${comment#"$DISABLED"}" != "$comment" ]; then
      echo "[firewall] SKIPPED (demo): $dir $proto $peer:$port $comment"
      continue
    fi
    case "$dir" in
      in)  $IPT -A INPUT  -p "$proto" -s "$peer" --dport "$port" -m conntrack --ctstate NEW \
             -m comment --comment "$comment" -j ACCEPT ;;
      out) $IPT -A OUTPUT -p "$proto" -d "$peer" --dport "$port" -m conntrack --ctstate NEW \
             -m comment --comment "$comment" -j ACCEPT ;;
      *)   echo "[firewall] bad rule: $dir $proto $peer $port"; exit 1 ;;
    esac
    echo "[firewall] ALLOW $dir $proto $peer:$port ($comment)"
  done

  # Явные финальные правила — чтобы в iptables -L -v были видны счётчики отброшенных пакетов.
  $IPT -A INPUT  -m comment --comment "default-deny-in"  -j DROP
  $IPT -A OUTPUT -m comment --comment "default-deny-out" -j REJECT
else
  echo "[firewall] disabled"
fi

exec su-exec app /app/service
