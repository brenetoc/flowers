-- Схема БД сервиса доставки цветов.
-- Выполняется автоматически при первом запуске primary-ноды (pg-0)
-- из /docker-entrypoint-initdb.d. Повторно: make db-reset (удалит данные!).

CREATE TABLE IF NOT EXISTS shops (
    id                 SERIAL PRIMARY KEY,
    name               TEXT         NOT NULL,
    address            TEXT         NOT NULL,
    lat                DOUBLE PRECISION NOT NULL CHECK (lat BETWEEN -90 AND 90),
    lon                DOUBLE PRECISION NOT NULL CHECK (lon BETWEEN -180 AND 180),
    delivery_radius_km DOUBLE PRECISION NOT NULL DEFAULT 5 CHECK (delivery_radius_km > 0),
    -- Храним только sha256 от токена: утечка БД не даёт войти в кабинет магазина.
    api_token_hash     CHAR(64)     NOT NULL UNIQUE,
    is_active          BOOLEAN      NOT NULL DEFAULT TRUE,
    created_at         TIMESTAMPTZ  NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS bouquets (
    id          SERIAL PRIMARY KEY,
    shop_id     INT         NOT NULL REFERENCES shops(id) ON DELETE CASCADE,
    name        TEXT        NOT NULL,
    description TEXT        NOT NULL DEFAULT '',
    price_rub   INT         NOT NULL CHECK (price_rub > 0),
    in_stock    BOOLEAN     NOT NULL DEFAULT TRUE,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS bouquets_shop_idx ON bouquets(shop_id);

CREATE TABLE IF NOT EXISTS orders (
    id             SERIAL PRIMARY KEY,
    tracking_code  CHAR(10)    NOT NULL UNIQUE,
    shop_id        INT         NOT NULL REFERENCES shops(id),
    -- Букет могут удалить из каталога, а заказ должен остаться: храним снимок названия и цены.
    bouquet_id     INT         REFERENCES bouquets(id) ON DELETE SET NULL,
    bouquet_name   TEXT        NOT NULL,
    price_rub      INT         NOT NULL,
    customer_name  TEXT        NOT NULL,
    customer_phone TEXT        NOT NULL,
    address        TEXT        NOT NULL,
    delivery_lat   DOUBLE PRECISION NOT NULL,
    delivery_lon   DOUBLE PRECISION NOT NULL,
    delivery_date  DATE        NOT NULL,
    delivery_slot  TEXT        NOT NULL CHECK (delivery_slot IN ('09-12','12-15','15-18','18-21')),
    comment        TEXT        NOT NULL DEFAULT '',
    status         TEXT        NOT NULL DEFAULT 'new'
                   CHECK (status IN ('new','assembling','delivering','done','cancelled')),
    created_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at     TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS orders_shop_idx ON orders(shop_id, created_at DESC);

CREATE TABLE IF NOT EXISTS notifications (
    id         SERIAL PRIMARY KEY,
    event_id   TEXT        NOT NULL UNIQUE,   -- идемпотентность обработки событий
    event_type TEXT        NOT NULL,
    order_id   INT         NOT NULL,
    shop_id    INT         NOT NULL,
    recipient  TEXT        NOT NULL,
    message    TEXT        NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS notifications_shop_idx ON notifications(shop_id, id DESC);
