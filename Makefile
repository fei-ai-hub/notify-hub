APP     := notify-hub
VERSION ?= v0.12.0
GO      ?= go
PYTHON  ?= python3
COMPOSE  = docker compose -f compose.yaml -f compose.dev.yaml

.PHONY: build run test test-race scripts-test fmt vet vulncheck check release-check test-e2e test-e2e-build docker-build up deploy down logs clean

build:
	CGO_ENABLED=0 $(GO) build -trimpath -ldflags="-s -w -X main.version=$(VERSION)" -o bin/$(APP) ./cmd/notify-hub

run:
	$(GO) run ./cmd/notify-hub

test:
	$(GO) test ./...

test-race:
	CGO_ENABLED=1 $(GO) test -race ./...

scripts-test:
	$(PYTHON) -m unittest discover -s scripts -p 'test_*.py'

fmt:
	gofmt -w .

vet:
	$(GO) vet ./...

vulncheck:
	$(GO) run golang.org/x/vuln/cmd/govulncheck@v1.11.0 ./...

check: fmt vet test scripts-test

release-check:
	$(PYTHON) scripts/check_release_version.py --version $(VERSION)

test-e2e:
	$(PYTHON) scripts/e2e_test.py

test-e2e-build:
	$(PYTHON) scripts/e2e_test.py --build

docker-build:
	$(COMPOSE) build

# 本地开发：允许从源码构建镜像，并以当前用户身份写入 ./data。
up:
	@mkdir -p data
	NOTIFY_DEV_UID=$$(id -u) NOTIFY_DEV_GID=$$(id -g) $(COMPOSE) up -d --build

# 生产部署：只拉取 GHCR 上已发布的固定版本镜像，禁止本地构建。
deploy:
	docker compose pull
	docker compose up -d

down:
	$(COMPOSE) down

logs:
	$(COMPOSE) logs -f --tail=100

clean:
	rm -rf bin
