-- RBAC: роли, права, пользователи (этап 7).
-- Пароли пользователей сюда не пишутся: auth-service при первом запуске создаёт
-- администратора и демо-пользователей с паролями из .env (ADMIN_PASSWORD, DEMO_PASSWORD).

CREATE TABLE IF NOT EXISTS roles (
    name        TEXT PRIMARY KEY CHECK (name ~ '^[a-z_]{3,32}$'),
    description TEXT    NOT NULL,
    is_builtin  BOOLEAN NOT NULL DEFAULT FALSE,
    needs_shop  BOOLEAN NOT NULL DEFAULT TRUE   -- роль привязана к магазину?
);

CREATE TABLE IF NOT EXISTS permissions (
    code        TEXT PRIMARY KEY,
    description TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS role_permissions (
    role       TEXT NOT NULL REFERENCES roles(name) ON DELETE CASCADE,
    permission TEXT NOT NULL REFERENCES permissions(code) ON DELETE CASCADE,
    PRIMARY KEY (role, permission)
);

CREATE TABLE IF NOT EXISTS users (
    id            SERIAL PRIMARY KEY,
    username      TEXT        NOT NULL UNIQUE CHECK (username ~ '^[a-z0-9_.-]{3,32}$'),
    password_hash TEXT        NOT NULL,
    role          TEXT        NOT NULL REFERENCES roles(name),
    shop_id       INT         REFERENCES shops(id),
    is_active     BOOLEAN     NOT NULL DEFAULT TRUE,
    created_by    INT         REFERENCES users(id),
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    last_login_at TIMESTAMPTZ
);
CREATE INDEX IF NOT EXISTS users_shop_idx ON users(shop_id);

INSERT INTO permissions (code, description) VALUES
 ('users:manage',          'Управление всеми пользователями и ролями платформы'),
 ('staff:manage',          'Управление флористами своего магазина'),
 ('roles:read',            'Просмотр ролей и прав'),
 ('shop:read',             'Просмотр профиля своего магазина'),
 ('bouquets:read',         'Просмотр каталога своего магазина'),
 ('bouquets:write',        'Создание, изменение и удаление букетов'),
 ('orders:read',           'Просмотр заказов своего магазина'),
 ('orders:update_status',  'Смена статуса заказов'),
 ('notifications:read',    'Просмотр уведомлений магазина')
ON CONFLICT DO NOTHING;

INSERT INTO roles (name, description, is_builtin, needs_shop) VALUES
 ('platform_admin', 'Администратор платформы',              TRUE, FALSE),
 ('shop_owner',     'Владелец магазина',                    TRUE, TRUE),
 ('florist',        'Флорист: заказы, без правки каталога', TRUE, TRUE)
ON CONFLICT DO NOTHING;

INSERT INTO role_permissions (role, permission) VALUES
 ('platform_admin', 'users:manage'),
 ('platform_admin', 'roles:read'),
 ('shop_owner', 'staff:manage'),
 ('shop_owner', 'roles:read'),
 ('shop_owner', 'shop:read'),
 ('shop_owner', 'bouquets:read'),
 ('shop_owner', 'bouquets:write'),
 ('shop_owner', 'orders:read'),
 ('shop_owner', 'orders:update_status'),
 ('shop_owner', 'notifications:read'),
 ('florist', 'shop:read'),
 ('florist', 'bouquets:read'),
 ('florist', 'orders:read'),
 ('florist', 'orders:update_status'),
 ('florist', 'notifications:read')
ON CONFLICT DO NOTHING;

GRANT SELECT, INSERT, UPDATE, DELETE ON ALL TABLES IN SCHEMA public TO flowers;
GRANT USAGE, SELECT ON ALL SEQUENCES IN SCHEMA public TO flowers;
