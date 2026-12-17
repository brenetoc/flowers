# Flowers MVP — все команды сборки, деплоя и демонстрации.
# Список команд: make help
SHELL := /bin/bash
.DEFAULT_GOAL := help

help: ## показать список команд
	@grep -E '^[a-zA-Z0-9_-]+:.*?## ' $(MAKEFILE_LIST) | awk 'BEGIN{FS=":.*?## "}{printf "  \033[36m%-16s\033[0m %s\n",$$1,$$2}'

# ---------- разработка ----------
test: ## юнит-тесты Go
	go test ./...

lint: ## go vet + проверка форматирования
	go vet ./...
	@test -z "$$(gofmt -l .)" || (echo "gofmt нужен для:"; gofmt -l .; exit 1)

# ---------- сборка и деплой ----------
env: ## создать .env из примера (если его нет)
	@test -f .env || (cp .env.example .env && echo "Создан .env — поменяйте пароли!")

build: env ## собрать Docker-образы микросервисов
	docker compose build

up: env ## собрать и запустить всю систему
	@echo "Сборка и запуск, ждём, пока все сервисы станут healthy (1-3 минуты)..."
	docker compose up -d --build --wait --wait-timeout 300
	@docker compose ps --format 'table {{.Service}}\t{{.Status}}'
	@echo; echo "Витрина:          http://localhost:8080"
	@echo   "Кабинет магазина: http://localhost:8080/shop.html  (токен: demo-arbat-token)"
	@echo   "RabbitMQ UI:      http://localhost:15672"

down: ## остановить систему (данные сохраняются)
	docker compose down

clean: ## остановить и УДАЛИТЬ все данные (volumes)
	docker compose down -v --remove-orphans

ps: ## статус контейнеров
	docker compose ps

logs: ## логи всех сервисов (Ctrl+C — выход)
	docker compose logs -f --tail=50 gateway catalog order notification

# ---------- демонстрация по этапам ----------
demo-stage2: ## этап 2: hello-world и все компоненты
	./scripts/demo-stage2.sh

demo-stage3: ## этап 3: БД (CRUD), кеш, брокер
	./scripts/demo-stage3.sh

demo-security: ## токены, IDOR, подделка заголовков, валидация
	./scripts/demo-security.sh

fw-show: ## этап 4: сегменты сети и все правила файрвола
	./scripts/fw-show.sh

fw-test: ## этап 4: разрешённые проходят, запрещённые — нет
	./scripts/fw-test.sh

fw-break: ## этап 4: запретить легитимное правило order->rabbit
	./scripts/fw-break.sh

fw-restore: ## этап 4: вернуть правило
	./scripts/fw-restore.sh

pg-status: ## этап 5: роли нод PostgreSQL
	./scripts/pg-status.sh

pg-failover: ## этап 5: авария primary и переключение на standby
	./scripts/pg-failover.sh

mq-status: ## этап 5: состояние кластера RabbitMQ
	./scripts/mq-status.sh

mq-failover: ## этап 5: авария ноды RabbitMQ
	./scripts/mq-failover.sh

backup: ## этап 5: резервная копия БД
	./scripts/backup.sh

restore: ## этап 5: восстановление из последнего бэкапа
	./scripts/restore.sh

demo-backup: ## этап 5: бэкап → удаление данных → восстановление
	./scripts/demo-backup.sh

.PHONY: help test lint env build up down clean ps logs demo-stage2 demo-stage3 demo-security \
	fw-show fw-test fw-break fw-restore pg-status pg-failover mq-status mq-failover backup restore demo-backup
