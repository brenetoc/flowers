-- Права для пользователя приложения (на случай, если init-скрипты выполняются от postgres).
GRANT SELECT, INSERT, UPDATE, DELETE ON ALL TABLES IN SCHEMA public TO flowers;
GRANT USAGE, SELECT ON ALL SEQUENCES IN SCHEMA public TO flowers;
