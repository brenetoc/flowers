#!/usr/bin/env bash
# Этап 7: весь входящий трафик — только по TLS; отзыв и замена сертификата.
source "$(dirname "$0")/lib.sh"
CA=pki/out/ca.crt

step "HTTP перенаправляется на HTTPS"
curl -s -o /dev/null -w '  http://localhost:8080/ → %{http_code} %{redirect_url}\n' http://localhost:8080/

step "Параметры TLS-соединения"
echo | openssl s_client -connect localhost:8443 -servername localhost -CAfile "$CA" 2>/dev/null \
  | grep -E "Protocol|Cipher|Verify return|subject=|issuer=" | sed 's/^/  /'

step "Устаревшие протоколы отклоняются (TLS 1.1)"
if curl -s -o /dev/null --tlsv1.1 --tls-max 1.1 https://localhost:8443/ 2>/dev/null; then fail "TLS 1.1 принят!"; else ok "TLS 1.1 отклонён"; fi

step "Текущий сертификат и проверка по списку отзыва (CRL)"
./scripts/pki.sh status

step "Сценарий компрометации ключа: отзываем текущий сертификат"
./scripts/pki.sh revoke
echo "  Клиент, проверяющий CRL, теперь отказывается подключаться:"
curl -sS -o /dev/null --crlfile pki/out/crl.pem https://localhost:8443/healthz 2>&1 | sed 's/^/  /' || true

step "Выпускаем новый сертификат и перечитываем его в nginx без остановки сервиса"
./scripts/pki.sh issue
sleep 1
echo "  Сервер теперь отдаёт сертификат с серийным номером:"
echo | openssl s_client -connect localhost:8443 -servername localhost 2>/dev/null | openssl x509 -noout -serial | sed 's/^/  /'
curl -sS -o /dev/null -w '  проверка с CRL → HTTP %{http_code}\n' --crlfile pki/out/crl.pem https://localhost:8443/healthz
