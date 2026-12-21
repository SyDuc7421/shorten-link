.PHONY: run build test migrate lint docker-up admin-grant admin-revoke seed-admin observe observe-down observe-check load

run:
	set -a && . ./.env && set +a && go run ./cmd/server

build:
	go build -o bin/server ./cmd/server
	go build -o bin/worker ./cmd/worker

test:
	go test ./...

migrate:
	set -a && . ./.env && set +a && migrate -path deploy/migrations -database "mysql://$$MYSQL_USER:$$MYSQL_PASSWORD@tcp($$MYSQL_HOST:$$MYSQL_PORT)/$$MYSQL_DB" up

lint:
	golangci-lint run ./...

docker-up:
	docker compose up -d

keys:
	mkdir -p keys
	openssl genrsa -out keys/private.pem 2048
	openssl rsa -in keys/private.pem -pubout -out keys/public.pem

admin-grant:
	set -a && . ./.env && set +a && go run ./cmd/server admin grant "$(EMAIL)"

admin-revoke:
	set -a && . ./.env && set +a && go run ./cmd/server admin revoke "$(EMAIL)"

seed-admin:
	set -a && . ./.env && set +a && \
	if [ -z "$$ADMIN_EMAIL" ]; then echo "set ADMIN_EMAIL and ADMIN_PASSWORD in .env"; exit 2; fi && \
	go run ./cmd/server admin create "$$ADMIN_EMAIL"


OBSERVE_COMPOSE = docker compose -f docker-compose.yml -f docker-compose.observability.yml --profile app
OBS_DIR = $(CURDIR)/deploy/observability

observe:
	$(OBSERVE_COMPOSE) up -d --build --wait
	@echo "Grafana:      http://localhost:3000 (admin / GRAFANA_ADMIN_PASSWORD, default admin)"
	@echo "Prometheus:   http://localhost:9090"
	@echo "Alertmanager: http://localhost:9093"

observe-down:
	$(OBSERVE_COMPOSE) down

observe-check:
	docker run --rm -v $(OBS_DIR)/prometheus:/etc/prometheus:ro --entrypoint promtool prom/prometheus:v3.16.0 check config /etc/prometheus/prometheus.yml
	docker run --rm -v $(OBS_DIR)/prometheus:/etc/prometheus:ro --entrypoint promtool prom/prometheus:v3.16.0 check rules /etc/prometheus/rules/shortlink.yml
	docker run --rm -v $(OBS_DIR)/alertmanager:/etc/alertmanager:ro --entrypoint amtool prom/alertmanager:v0.35.0 check-config /etc/alertmanager/alertmanager.yml
	docker run --rm -v $(OBS_DIR)/alloy:/etc/alloy:ro grafana/alloy:v1.22.0 fmt --test /etc/alloy/config.alloy > /dev/null && echo "alloy fmt: OK"

load:
	$(OBSERVE_COMPOSE) --profile tools run --rm k6 run /scripts/load.js
