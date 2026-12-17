# 🌷 Flowers MVP — маркетплейс доставки цветов

Учебный проект по курсу «Безопасность ВС»: безопасное микросервисное приложение на Go.

Покупатель без регистрации указывает, куда доставить, видит ближайшие магазины, которые туда возят,
выбирает букет и оформляет заказ. По коду отслеживания он смотрит статус. Магазин входит в кабинет по API-токену,
ведёт каталог и меняет статусы заказов. Каждое изменение статуса порождает уведомление через RabbitMQ.

## Архитектура

```
 браузер ──► frontend (nginx) ──► gateway ──┬──► catalog ──► pgpool ─► pg-0 (primary) ⇄ pg-1 (standby)
   :8080        edge                 app    │        └────► redis (кеш, GEO-индекс)
                                            ├──► order ───► pgpool
                                            │      └──────► rabbit-1 ⇄ rabbit-2 ⇄ rabbit-3 (quorum queue)
                                            └──► notification ◄── rabbit (order.created / order.status_changed)
```

| Компонент | Технология | Роль |
|---|---|---|
| frontend | nginx + HTML/JS | Витрина `/` и кабинет магазина `/shop.html`, проксирует `/api` в gateway |
| gateway | Go, chi | Единая точка входа: маршрутизация, проверка токена, проставление `X-Shop-ID` |
| catalog | Go | Магазины, поиск ближайших (Redis GEO), CRUD букетов с кешем |
| order | Go | Заказы, отслеживание, статусы, публикация событий |
| notification | Go | Потребитель событий, сохранение уведомлений |
| PostgreSQL ×2 + repmgr + pgpool | bitnamilegacy-образы | БД с автоматическим failover |
| Redis | redis:7.4 | Кеш каталога, GEO-индекс, кеш токенов |
| RabbitMQ ×3 | rabbitmq:3.13 | Кластер брокера, quorum-очередь |

## Быстрый старт

Нужны Docker (с Compose v2), make, curl. Go 1.24+ нужен только для запуска тестов.

```bash
cp .env.example .env     # поменяйте пароли
make up                  # сборка и запуск, 1–3 минуты при первом запуске
open http://localhost:8080
```

Демо-токены магазинов: `demo-arbat-token`, `demo-sokol-token`, `demo-taganka-token`, `demo-yugozapad-token`.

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

Доступ «магазин» требует заголовка `Authorization: Bearer <token>`.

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

Подробнее: [docs/network.md](docs/network.md), [docs/reliability.md](docs/reliability.md), [docs/testcases.md](docs/testcases.md).

## Структура репозитория

```
cmd/{gateway,catalog,order,notification}/  — main.go каждого сервиса + тесты
internal/platform/                         — общий код: HTTP, БД, RabbitMQ с переподключением, гео
db/                                        — 01_schema.sql, 02_seed.sql, 03_grants.sql
deploy/firewall/                           — entrypoint.sh (iptables) и правила для каждого сервиса
deploy/rabbitmq/rabbitmq.conf              — конфигурация кластера
frontend/                                  — nginx.conf и статика
scripts/                                   — демо-скрипты, бэкап и восстановление
docs/                                      — сети, надёжность, тест-кейсы
```
