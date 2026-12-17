# WAF (этап 8)

WAF — контейнер `waf` на базе образа `owasp/modsecurity-crs:nginx-alpine`:
nginx + ModSecurity v3 + OWASP Core Rule Set. Он же завершает TLS и отдаёт статику.
Все запросы к API проходят через WAF, обойти его нельзя: HAProxy и сервисы находятся в закрытых сетях.

Файлы конфигурации:
- `deploy/waf/default.conf.template` — nginx: TLS, лимит запросов, проксирование в HAProxy;
- `deploy/waf/custom-rules.conf` — собственные правила ModSecurity (подключаются до OWASP CRS).

## Правила

| № | Правило | Где | Ответ | Зачем |
|---|---|---|---|---|
| 1 | Не больше **10 запросов к API в минуту** с одного IP | nginx `limit_req` (10r/m, burst 9) | 429 | Защита от перебора, парсинга каталога и простого DoS |
| 2 | Запрет доступа к служебным файлам: `/.env`, `/.git/…`, `*.sql`, `*.bak`, `/backup…` | ModSecurity, id 10001 | 403 | Боты массово ищут утёкшие секреты и бэкапы |
| 3 | Блокировка сканеров уязвимостей по User-Agent (sqlmap, nikto, nmap, nuclei…) | ModSecurity, id 10002 | 403 | Отсекает автоматическую разведку |
| 4 | Тело запросов к API — только `application/json` | ModSecurity, id 10004 | 415 | Сужает поверхность атаки на разбор тела |
| + | OWASP CRS: SQL-инъекции, XSS, path traversal, RCE и др. (paranoia level 1) | OWASP CRS | 403 | Базовая защита от атак из OWASP Top 10 |

Исключения из лимита (правило 1): 172.30.1.1 — ноутбук администратора, 172.30.1.90 — генератор нагрузки k6.
Убрать исключение — удалить строку в блоке `geo` и выполнить `docker compose restart waf`.

Методы PUT/PATCH/DELETE разрешены явно (`ALLOWED_METHODS`): по умолчанию CRS пропускает только GET/HEAD/POST/OPTIONS.

## Процедура проверки

```bash
make waf-test
```

Скрипт отправляет запросы из отдельных контейнеров («внешних клиентов» 172.30.1.77 и 172.30.1.79) и сверяет коды ответа:

| Проверка | Ожидаемый код |
|---|---|
| Обычная страница и API | 200 |
| `/.env`, `/.git/config`, `/backup.sql` | 403 |
| User-Agent `sqlmap`, `Nikto` | 403 |
| POST в API с `Content-Type: text/plain` | 415 |
| SQL-инъекция `?id=1' OR '1'='1`, `UNION SELECT`, XSS `<script>` | 403 |
| 15 запросов к API подряд с одного адреса | 10 × 200, затем 429 |

В конце скрипт показывает, какие правила сработали, по журналу WAF (`Access denied … [id "10001"]`,
`limiting requests`). В этапе 10 эти же записи попадают в Graylog.

Ручная проверка:
```bash
curl -sk -o /dev/null -w '%{http_code}\n' https://localhost:8443/.env                 # 403
curl -sk -o /dev/null -w '%{http_code}\n' -A sqlmap https://localhost:8443/          # 403
curl -sk -o /dev/null -w '%{http_code}\n' "https://localhost:8443/?q=<script>"       # 403
```
