# 🌷 Flowers MVP — маркетплейс доставки цветов

Учебный проект по курсу «Безопасность ВС»: безопасное микросервисное приложение на Go.

Покупатель без регистрации указывает, куда доставить, видит ближайшие магазины, которые туда возят,
выбирает букет и оформляет заказ. По коду отслеживания он смотрит статус. Магазин входит в кабинет по API-токену,
ведёт каталог и меняет статусы заказов. Каждое изменение статуса порождает уведомление через RabbitMQ.

## Архитектура

```
 браузер ─HTTPS─► WAF (nginx+ModSecurity, TLS, лимит) ─► HAProxy ─► gateway ×3 ─┬─► catalog ×3 (через HAProxy) ─► Redis, pgpool
   :8443            edge                                                           ├─► order ─► RabbitMQ ×3 ─► notification
                                                                                   └─► auth (пользователи, роли, сессии)
                                    pgpool ─► pg-0 (primary) ⇄ pg-1 (standby)
```

| Компонент | Технология | Роль |
|---|---|---|
| waf | nginx + ModSecurity + OWASP CRS | TLS, WAF, лимит 10 запросов/мин, статика (витрина, кабинет, админка) |
| haproxy | HAProxy 3.0 | балансировка gateway ×3 и catalog ×3, health-check, статистика |
| gateway ×3 | Go, chi | маршрутизация, аутентификация, RBAC, ACL по IP |
| auth | Go | пользователи, роли и права, вход по паролю, сессии |
| catalog ×3 | Go | магазины, поиск ближайших (Redis GEO), CRUD букетов с кешем |
| order | Go | заказы, отслеживание, статусы, публикация событий |
| notification | Go | потребитель событий, сохранение уведомлений |
| PostgreSQL ×2 + repmgr + pgpool | bitnamilegacy-образы | БД с автоматическим failover |
| Redis | redis:7.4 | кеш каталога, GEO-индекс, сессии |
| RabbitMQ ×3 | rabbitmq:3.13 | кластер брокера, quorum-очередь |

## Быстрый старт

Нужны Docker (с Compose v2), make, curl, jq, openssl. Go нужен только для запуска тестов.

```bash
cp .env.example .env     # поменяйте пароли
make up                  # создаст учебный CA и сертификат, соберёт и запустит систему
```

- Витрина: https://localhost:8443
- Кабинет магазина: https://localhost:8443/shop.html — `arbat_owner` / `DEMO_PASSWORD` (флорист: `arbat_florist`)
- Пользователи и роли: https://localhost:8443/admin.html — `admin` / `ADMIN_PASSWORD`
- HAProxy: http://localhost:8404/stats, RabbitMQ: http://localhost:15672

## API (через gateway, префикс `/api`)

| Метод | Путь | Доступ | Описание |
|---|---|---|---|
| GET | `/hello` | все | hello-world всех сервисов |
| GET | `/shops/nearby?lat=&lon=` | все | ближайшие магазины, доставляющие в точку |
| GET | `/shops/{id}/bouquets` | все | букеты магазина (заголовок `X-Cache: HIT/MISS`) |
| POST | `/orders` | все | оформить заказ, в ответе `tracking_code` |
| GET | `/orders/track/{code}` | все | статус заказа по коду |
| GET | `/my/shop` | магазин | профиль магазина |
| GET/POST | `/my/bouquets` | магазин | список / создание букета |
| PUT/DELETE | `/my/bouquets/{id}` | магазин | изменение / удаление своего букета |
| GET | `/my/orders` | магазин | свои заказы |
| PATCH | `/my/orders/{id}/status` | магазин | `new→assembling→delivering→done`, `→cancelled` |
| GET | `/my/notifications` | магазин | уведомления |

Кабинет и администрирование требуют `Authorization: Bearer <token>` (выдаёт `POST /api/auth/login`)
и соответствующего права роли. Полная таблица маршрутов и прав — `cmd/gateway/main.go`, функция `routes`.
Ещё маршруты: `POST /api/auth/login|logout`, `GET /api/auth/me`, `GET|POST /api/admin/users`,
`PATCH /api/admin/users/{id}`, `GET|POST /api/admin/roles`, `PUT /api/admin/roles/{name}/permissions`.

## Демонстрация по этапам

| Этап | Команда | Что показывает |
|---|---|---|
| 2 | `make up`, `make demo-stage2` | сборка и деплой, hello-world, отдельные контейнеры, БД/кеш/брокер |
| 3 | `make demo-stage3` | INSERT/SELECT/UPDATE/DELETE, кеш HIT/MISS и инвалидация, события в брокере |
| — | `make demo-security` | 401 без токена, IDOR → 404, подделка `X-Shop-ID`, валидация |
| 4 | `make fw-show`, `make fw-test` | сегменты, все правила, разрешённые и запрещённые соединения |
| 4 | `make fw-break`, `make fw-restore` | запрет легитимного правила → ошибки |
| 5 | `make pg-failover` | SIGKILL primary → переключение на standby, замер RTO |
| 5 | `make mq-failover` | SIGKILL ноды RabbitMQ → сообщения не теряются |
| 5 | `make demo-backup` | бэкап → удаление данных → восстановление |
| 6 | `make lb-status`, `make loadtest`, `make lb-failover` | реплики за HAProxy, нагрузочный тест k6, отказ реплик под нагрузкой |
| 7 | `make rbac-test`, `make acl-test`, `make tls-demo` | роли и права, ACL по IP, TLS, отзыв и замена сертификата |
| 8 | `make waf-test` | лимит 10 запросов/мин, служебные файлы, сканеры, JSON-only, SQLi/XSS |

Подробнее: [network](docs/network.md), [reliability](docs/reliability.md), [loadbalancing](docs/loadbalancing.md),
[security](docs/security.md), [waf](docs/waf.md), [testcases](docs/testcases.md).

## Структура репозитория

```
cmd/{gateway,auth,catalog,order,notification}/ — main.go каждого сервиса + тесты
internal/platform/                         — общий код: HTTP, метрики, логи, пароли, RabbitMQ, гео
db/                                        — схема, демо-данные, RBAC (01–04_*.sql)
deploy/firewall/                           — entrypoint.sh (iptables) и правила для каждого сервиса
deploy/haproxy/, deploy/waf/, deploy/pki/  — балансировщик, WAF, учебный CA
deploy/rabbitmq/rabbitmq.conf              — конфигурация кластера
loadtest/load.js                           — сценарий нагрузочного теста k6
frontend/                                  — nginx.conf и статика
scripts/                                   — демо-скрипты, бэкап и восстановление
docs/                                      — сети, надёжность, тест-кейсы
```
