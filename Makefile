# One entry point for the whole project; run every target from the repo root.
#
#   backend/    Go server (module github.com/rafael-aba/encomendas-crochet/backend)
#   frontend/   React app; its build goes into backend/web/dist
#   infra/      Dockerfile, local Compose file, NAS deployment files
#   docs/       design and setup notes

IMAGE       ?= ghcr.io/rafael-aba/encomendas-crochet
MONGO_IMAGE ?= mongo:9.0.8
DEV_MONGO   := encomendas-dev-mongo
TEST_MONGO  := encomendas-test-mongo
LOCAL       := docker compose -f infra/compose.local.yaml

.PHONY: help run key mongo-up mongo-down web web-dev web-check build test vet \
        image local-up local-down

help: ## List the targets
	@grep -E '^[a-z-]+:.*## ' $(MAKEFILE_LIST) | awk -F':.*## ' '{printf "  %-11s %s\n", $$1, $$2}'

# --- Local development ---------------------------------------------------

# set -a exports every variable the .env file defines.
run: ## Run the server on http://localhost:8080 with backend/.env (needs `make mongo-up`)
	@test -f backend/.env || { echo "No backend/.env yet: cp backend/.env.example backend/.env and fill it in"; exit 1; }
	cd backend && set -a && . ./.env && set +a && go run ./cmd/server

key: ## Print a new random TOKEN_KEY for backend/.env or the TrueNAS YAML
	@head -c 32 /dev/urandom | base64

mongo-up: ## Start a local MongoDB for `make run` on 127.0.0.1:27017 (data kept in a Docker volume)
	@docker start $(DEV_MONGO) >/dev/null 2>&1 || \
	  docker run -d --name $(DEV_MONGO) -p 127.0.0.1:27017:27017 -v $(DEV_MONGO):/data/db $(MONGO_IMAGE) >/dev/null
	@echo "MongoDB on 127.0.0.1:27017 (MONGODB_HOST=127.0.0.1 in backend/.env)"

mongo-down: ## Stop the local MongoDB (its data stays in the volume)
	docker stop $(DEV_MONGO)

web: ## Type-check and build the frontend into backend/web/dist
	cd frontend && npm ci && npm run build

web-dev: ## Vite with live reload on http://localhost:5173 (needs `make run` too)
	cd frontend && npm run dev

web-check: ## Type-check the frontend
	cd frontend && npm run check

build: web ## Build the frontend, then the server binary into backend/bin/server
	cd backend && go build -o bin/server ./cmd/server

# A throwaway MongoDB (same version as the NAS) for the tests; removed
# afterwards even if tests fail. Each test uses its own database inside it.
test: ## Run the Go tests against a throwaway MongoDB container
	@docker rm -f $(TEST_MONGO) >/dev/null 2>&1 || true
	@docker run -d --rm --name $(TEST_MONGO) -p 127.0.0.1:27018:27017 $(MONGO_IMAGE) >/dev/null
	@until docker exec $(TEST_MONGO) mongosh --quiet --eval 'db.runCommand({ping: 1})' >/dev/null 2>&1; do sleep 1; done
	@cd backend && MONGODB_TEST_URI=mongodb://127.0.0.1:27018 go test $(TESTFLAGS) ./...; status=$$?; \
	  docker rm -f $(TEST_MONGO) >/dev/null; exit $$status

vet: ## Run go vet
	cd backend && go vet ./...

# --- Container -------------------------------------------------------------
# Images for the NAS are built and pushed by GitHub Actions on every push to
# main (.github/workflows/image.yml). These targets are for checking the
# image locally.

image: ## Build the image locally (linux/amd64) as $(IMAGE):local
	docker buildx build --platform linux/amd64 -f infra/Dockerfile -t $(IMAGE):local --load .

local-up: image ## Run that image plus a MongoDB on http://localhost:8086 (placeholder Google settings)
	$(LOCAL) up -d

local-down: ## Stop the local containers (data stays in its volume)
	$(LOCAL) down
