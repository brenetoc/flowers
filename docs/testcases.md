# Тест-кейсы

Автоматические юнит-тесты: `make test`. Интеграционные сценарии проверяются скриптами `make demo-*` и `make fw-*`, `pg-*`, `mq-*`.

| ID | Этап | Сценарий | Ожидаемый результат | Как проверить |
|---|---|---|---|---|
| T2-1 | 2 | Запрос `/api/hello` | 200, ответ от gateway, catalog, order, notification | `make demo-stage2` |
| T2-2 | 2 | Развёртывание с нуля | Все 12 контейнеров в статусе running/healthy | `make clean && make up` |
| T3-1 | 3 | Магазин создаёт, меняет и удаляет букет | 201 → 200 → 204; запись в `bouquets` появляется, меняется, исчезает | `make demo-stage3` |
| T3-2 | 3 | Два запроса каталога подряд | Первый `X-Cache: MISS`, второй `HIT`, ключ в Redis с TTL 60 с | `make demo-stage3` |
| T3-3 | 3 | Изменение букета | Кеш инвалидирован, следующий запрос MISS | `make demo-stage3` |
| T3-4 | 3 | Оформление заказа | 201 + `tracking_code`, в `notifications` запись `order.created` | `make demo-stage3` |
| T3-5 | 3 | Смена статуса магазином | Событие `order.status_changed`, уведомление покупателю | `make demo-stage3` |
| T3-6 | 3 | Поиск ближайших из центра | Магазины по возрастанию расстояния, только те, чей радиус покрывает точку | `make demo-stage3`, UI |
| T3-7 | 3 | `FLUSHALL` в Redis, снова поиск | GEO-индекс пересобран из Postgres, результат тот же | `docker compose exec redis redis-cli -a $REDIS_PASSWORD FLUSHALL` + UI |
| T3-8 | 3 | Букет магазина 1 заказан как у магазина 2 | 400 | `make demo-security` |
| T3-9 | 3 | Отслеживание по коду | Статус и дата доставки, без персональных данных | `make demo-stage3` |
| T3-10 | 3 | Адрес вне радиуса доставки | 422 с расстоянием | `make demo-security` |
| TS-1 | sec | Магазин 2 запрашивает свои заказы | Заказов магазина 1 в ответе нет | `make demo-security` |
| TS-2 | sec | Магазин 2 меняет статус заказа магазина 1 (IDOR) | 404, статус не изменился | `make demo-security` |
| TS-3 | sec | Кабинет без токена или с неверным токеном | 401 | `make demo-security` |
| TS-4 | sec | Клиент шлёт поддельный `X-Shop-ID` / обращается к сервису в обход gateway | 401 / соединение заблокировано файрволом | `make demo-security` |
| TS-5 | sec | Запрос `/api/internal/*` снаружи | 404 | `make demo-security` |
| TS-6 | sec | Недопустимый переход статуса `new → done` | 409 | `make demo-security` |
| T4-1 | 4 | Показать все правила | Сегменты, файлы правил, применённые iptables | `make fw-show` |
| T4-2 | 4 | Разрешённые соединения | Все `allow` проходят | `make fw-test` |
| T4-3 | 4 | Запрещённые соединения | Все `deny` блокируются, растут счётчики default-deny | `make fw-test` |
| T4-4 | 4 | Убрали правило order→rabbit | Заказ → 503, в логах ошибки публикации, healthcheck order красный | `make fw-break` |
| T5-1 | 5 | SIGKILL primary PostgreSQL | Standby становится primary, запись восстанавливается ≤ 30 с, данные на месте | `make pg-failover` |
| T5-2 | 5 | Возврат упавшей ноды | Нода возвращается как standby | `make pg-failover` (конец) |
| T5-3 | 5 | SIGKILL ноды RabbitMQ | Публикация продолжается, накопленные сообщения не теряются | `make mq-failover` |
| T5-4 | 5 | Бэкап → удаление данных → восстановление | Количество заказов как до удаления | `make demo-backup` |
| T5-5 | 5 | Redis недоступен | Поиск работает (`X-Geo-Source: postgres`), каталог отдаётся из БД | `docker compose stop redis` + UI |
