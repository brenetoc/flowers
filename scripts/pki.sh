#!/usr/bin/env bash
# Учебный удостоверяющий центр (этап 7): выпуск, отзыв и замена TLS-сертификата сервера.
#
#   scripts/pki.sh init      — создать CA и первый сертификат сервера (если их ещё нет)
#   scripts/pki.sh issue     — выпустить новый сертификат сервера (ключ тоже новый)
#   scripts/pki.sh revoke    — отозвать текущий сертификат сервера и обновить CRL
#   scripts/pki.sh rotate    — плановая замена: выпустить новый, отозвать старый, перезагрузить nginx
#   scripts/pki.sh status    — показать текущий сертификат и проверить его по CRL
#
# Ключи — ECDSA P-256. Серверный сертификат живёт 90 дней, CA — 10 лет.
set -euo pipefail
cd "$(dirname "$0")/.."
CA=pki/ca
OUT=pki/out
CNF=deploy/pki/openssl.cnf

say() { echo "==> $*"; }

gen_crl() {
  openssl ca -config "$CNF" -gencrl -out "$CA/crl.pem" 2>/dev/null
  cp "$CA/crl.pem" "$OUT/crl.pem"
}

init_ca() {
  if [ -f "$CA/ca.crt" ]; then return; fi
  say "Создаём удостоверяющий центр Flowers Root CA"
  mkdir -p "$CA/private" "$CA/newcerts" "$CA/certs" "$OUT"
  chmod 700 "$CA/private"
  : > "$CA/index.txt"
  echo 1000 > "$CA/serial"
  echo 1000 > "$CA/crlnumber"
  openssl ecparam -name prime256v1 -genkey -noout -out "$CA/private/ca.key"
  chmod 600 "$CA/private/ca.key"
  openssl req -config "$CNF" -new -x509 -days 3650 -key "$CA/private/ca.key" \
    -subj "/O=Flowers MVP/CN=Flowers Root CA" -extensions v3_ca -out "$CA/ca.crt"
  cp "$CA/ca.crt" "$OUT/ca.crt"
  gen_crl
}

issue() {
  init_ca
  local ts; ts=$(date +%Y%m%d%H%M%S)
  say "Выпускаем сертификат сервера (localhost, flowers.local, waf, 127.0.0.1)"
  openssl ecparam -name prime256v1 -genkey -noout -out "$CA/certs/server-$ts.key"
  openssl req -config "$CNF" -new -key "$CA/certs/server-$ts.key" \
    -subj "/O=Flowers MVP/CN=localhost" -out "$CA/certs/server-$ts.csr"
  openssl ca -config "$CNF" -batch -notext -extensions server_cert \
    -in "$CA/certs/server-$ts.csr" -out "$CA/certs/server-$ts.crt" 2>/dev/null
  cp "$CA/certs/server-$ts.crt" "$OUT/server.crt"
  # nginx в контейнере работает не от root, поэтому ключ должен быть читаемым для него.
  cp "$CA/certs/server-$ts.key" "$OUT/server.key"
  chmod 644 "$OUT/server.key"
  gen_crl
  openssl x509 -in "$OUT/server.crt" -noout -serial -subject -enddate
}

revoke_current() {
  [ -f "$OUT/server.crt" ] || { echo "Нет текущего сертификата"; exit 1; }
  local serial; serial=$(openssl x509 -in "$OUT/server.crt" -noout -serial | cut -d= -f2)
  say "Отзываем сертификат serial=$serial (причина: keyCompromise)"
  openssl ca -config "$CNF" -revoke "$CA/newcerts/$serial.pem" -crl_reason keyCompromise 2>/dev/null || true
  gen_crl
}

reload_nginx() {
  if docker compose ps --status running --services 2>/dev/null | grep -qx waf; then
    say "Перечитываем сертификат в nginx без остановки (nginx -s reload)"
    docker compose exec -T waf nginx -s reload
  fi
}

status() {
  say "Текущий сертификат сервера"
  openssl x509 -in "$OUT/server.crt" -noout -serial -subject -issuer -startdate -enddate -ext subjectAltName
  say "Проверка цепочки и отзыва (CRL)"
  openssl verify -crl_check -CAfile "$OUT/ca.crt" -CRLfile "$OUT/crl.pem" "$OUT/server.crt" || true
  say "Список отозванных сертификатов (CRL)"
  openssl crl -in "$OUT/crl.pem" -noout -text | grep -E "Serial Number|Revocation Date|Reason|Next Update" || echo "  (пусто)"
}

case "${1:-}" in
  init)   if [ -f "$OUT/server.crt" ]; then echo "PKI уже создана (pki/out)"; else issue; fi ;;
  issue)  issue; reload_nginx ;;
  revoke) revoke_current ;;
  rotate)
    old=$(openssl x509 -in "$OUT/server.crt" -noout -serial | cut -d= -f2)
    issue
    say "Отзываем старый сертификат serial=$old (причина: superseded)"
    openssl ca -config "$CNF" -revoke "$CA/newcerts/$old.pem" -crl_reason superseded 2>/dev/null || true
    gen_crl
    reload_nginx ;;
  status) status ;;
  *) sed -n '2,10p' "$0"; exit 1 ;;
esac
