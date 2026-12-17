#!/usr/bin/env bash
source "$(dirname "$0")/lib.sh"
step "Роли нод PostgreSQL"
for n in pg-0 pg-1; do printf '%-5s %s\n' "$n" "$(pg_role "$n")"; done
step "Как видит кластер pgpool (SHOW pool_nodes)"
psql_app -c 'SHOW pool_nodes;' | cut -c1-140
step "Репликация на primary (pg_stat_replication)"
for n in pg-0 pg-1; do
  if [ "$(pg_role "$n")" = primary ]; then
    docker compose exec -T -e PGPASSWORD="$PG_ADMIN_PASSWORD" "$n" psql -h 127.0.0.1 -U postgres \
      -c 'select client_addr, state, sync_state, replay_lag from pg_stat_replication;'
  fi
done
