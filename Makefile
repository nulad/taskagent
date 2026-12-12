.PHONY: build run test lint docker-build data-dir compose-up compose-down compose-logs compose-smoke compose-run-seed

build:
	go build ./...

run:
	go run ./cmd/server

test:
	go test ./...

lint:
	go vet ./...

docker-build:
	docker build -t taskagent:local .

# Resolve ownership inside the exact image that will run SQLite.
data-dir:
	@docker image inspect taskagent:local >/dev/null 2>&1 || $(MAKE) docker-build
	@mkdir -p ./data
	docker run --rm --user root -v "$(CURDIR)/data:/data" --entrypoint chown taskagent:local appuser:appgroup /data
	docker run --rm -v "$(CURDIR)/data:/data" --entrypoint sh taskagent:local -ec 'probe=$$(mktemp /data/.write-XXXXXX); rm "$$probe"; test ! -e /data/taskagent.db || test -w /data/taskagent.db'

compose-up: docker-build
	$(MAKE) data-dir
	docker compose up --no-build

compose-down:
	docker compose down

compose-logs:
	docker compose logs -f taskagent

compose-smoke:
	@bash ./scripts/container-smoke.sh

compose-run-seed: data-dir
	@echo "Creating first API key..."
	@if [ -z "${SEED_USER}" ]; then echo "Error: SEED_USER not set"; exit 1; fi
	@if [ -z "${LABEL}" ]; then echo "Error: LABEL not set"; exit 1; fi
	docker compose run --rm taskagent seed --user "$$SEED_USER" --label "$$LABEL"
