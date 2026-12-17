# Один Dockerfile на все Go-сервисы: какой собрать — передаётся через --build-arg SERVICE.

# ---------- этап сборки ----------
FROM golang:1.24-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd ./cmd
COPY internal ./internal
ARG SERVICE
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/service ./cmd/${SERVICE}

# ---------- финальный образ ----------
FROM alpine:3.20
# iptables — встроенный файрвол контейнера, su-exec — сброс root после настройки правил,
# netcat/wget — для демонстрации разрешённых и запрещённых соединений.
RUN apk add --no-cache iptables iptables-legacy su-exec ca-certificates wget netcat-openbsd \
 && adduser -D -H -u 10001 app
COPY --from=build /out/service /app/service
COPY deploy/firewall/entrypoint.sh /entrypoint.sh
RUN chmod +x /entrypoint.sh
EXPOSE 8080
ENTRYPOINT ["/entrypoint.sh"]
