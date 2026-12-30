# NOFX Makefile for testing and development

# dev-offline 送测栈 override（容器名 nofx-dev-offline / nofx-dev-offline-backend、数据卷与密钥沿用）
NOFX_DEV_OVERRIDE ?= /Users/hsikey/Trading/nofx/.nofx-local/dev-offline/compose.override.yml
COMPOSE_DEV = docker compose -f docker-compose.yml -f $(NOFX_DEV_OVERRIDE)
NOFX_FRONTEND_PORT ?= 1188

# 主栈（生产候选）变量：重建在 main 仓执行；默认路径面向本机主仓，可命令行覆盖
MAIN_STACK_DIR ?= /Users/hsikey/Trading/nofx
MAIN_STACK_COMPOSE ?= $(MAIN_STACK_DIR)/.nofx-local/compose.yml
MAIN_STACK_FRONTEND_PORT ?= 8888
MAIN_STACK_SHA ?=

# 单服务更新：SERVICE=nofx|nofx-frontend|nofx-harness|harness，NOFX_UPDATE_STACK=main|dev-offline|iso。
# 只构建、改标签并重建目标服务，其他容器 ID 必须不变；协议或存储不兼容时
# 需要 NOFX_UPDATE_COORDINATED=1 明确改为整栈协调更新。宿主端口变化会失败，只有确实
# 要换端口时才传 NOFX_UPDATE_EXPECT_PORT_CHANGE=1。iso 与送测栈的构建把 HEAD 传给
# BUILD_SHA，镜像的 revision 标签才带真实提交。
NOFX_UPDATE_STACK ?= dev-offline
NOFX_UPDATE_SHA ?= $(shell git rev-parse --short HEAD 2>/dev/null)
NOFX_UPDATE_IMAGE ?=
NOFX_UPDATE_NO_BUILD ?=
NOFX_UPDATE_COORDINATED ?=
NOFX_UPDATE_EXPECT_PORT_CHANGE ?=

# 部署工具：纯 Go，交叉编译为宿主可执行文件（宿主无 Go）。
DEPLOY ?= ./scratch/deploy

.PHONY: help test test-backend test-frontend test-coverage clean ci-local up main-stack infra-check update-service deploy-build

# go 命令：宿主机没有 Go 时经 scripts/go 在 Docker 里执行（golang:1.25-alpine + gcc），
# 门禁 make test / make build 因此在本机可复现；有 Go 的机器直接用宿主机的 go。
GO ?= ./scripts/go

# Default target
help:
	@echo "NOFX Testing & Development Commands"
	@echo ""
	@echo "Testing:"
	@echo "  make test                 - Run all tests (backend + frontend)"
	@echo "  make test-backend         - Run backend tests only"
	@echo "  make test-frontend        - Run frontend tests only"
	@echo "  make test-coverage        - Generate backend coverage report"
	@echo ""
	@echo "Build:"
	@echo "  make build                - Build backend binary"
	@echo "  make build-frontend       - Build frontend"
	@echo ""
	@echo "Delivery gate:"
	@echo "  make ci-local             - Full local gate (tests, build, infra-check, images)"
	@echo ""
	@echo "Deploy & infra:"
	@echo "  make up                   - Rebuild dev-offline test stack (fixed containers)"
	@echo "  make main-stack           - Rebuild main stack from clean checkout (D20 guarded)"
	@echo "  make update-service       - Rebuild only SERVICE in NOFX_UPDATE_STACK (default dev-offline)"
	@echo "  make infra-check          - Validate dockerignore, compose config, healthcheck, context"
	@echo ""
	@echo "Clean:"
	@echo "  make clean                - Clean build artifacts and test cache"

# =============================================================================
# Testing
# =============================================================================

# Run all tests
test:
	@echo "🧪 Running backend tests..."
	$(GO) test -v ./...
	@echo ""
	@echo "🧪 Running frontend tests..."
	cd web && npm run test
	@echo "✅ All tests completed"

# Backend tests only
test-backend:
	@echo "🧪 Running backend tests..."
	$(GO) test -v ./...

# Frontend tests only
test-frontend:
	@echo "🧪 Running frontend tests..."
	cd web && npm run test

# Coverage report
test-coverage:
	@echo "📊 Generating coverage..."
	$(GO) test -coverprofile=coverage.out ./...
	$(GO) tool cover -html=coverage.out -o coverage.html
	@echo "✅ Backend coverage: coverage.html"

# =============================================================================
# Build
# =============================================================================

# Build backend binary
build:
	@echo "🔨 Building backend..."
	$(GO) build -o nofx
	@echo "✅ Backend built: ./nofx"

# Build frontend
build-frontend:
	@echo "🔨 Building frontend..."
	cd web && npm run build
	@echo "✅ Frontend built: ./web/dist"

# =============================================================================
# Development
# =============================================================================

# Run backend in development mode
run:
	@echo "🚀 Starting backend..."
	go run main.go

# Run frontend in development mode
run-frontend:
	@echo "🚀 Starting frontend dev server..."
	cd web && npm run dev

# Format Go code
fmt:
	@echo "🎨 Formatting Go code..."
	$(GO) fmt ./...
	@echo "✅ Code formatted"

# Lint Go code (requires golangci-lint)
lint:
	@echo "🔍 Linting Go code..."
	golangci-lint run
	@echo "✅ Linting completed"

# =============================================================================
# Clean
# =============================================================================

clean:
	@echo "🧹 Cleaning..."
	rm -f nofx
	rm -f coverage.out coverage.html
	rm -rf web/dist
	$(GO) clean -testcache
	@echo "✅ Cleaned"

# =============================================================================
# Docker
# =============================================================================

# Build Docker images
docker-build:
	@echo "🐳 Building Docker images..."
	docker compose build
	@echo "✅ Docker images built"

# Run Docker containers
docker-up:
	@echo "🐳 Starting Docker containers..."
	docker compose up -d
	@echo "✅ Docker containers started"

# Stop Docker containers
docker-down:
	@echo "🐳 Stopping Docker containers..."
	docker compose down
	@echo "✅ Docker containers stopped"

# View Docker logs
docker-logs:
	docker compose logs -f

# =============================================================================
# Dependencies
# =============================================================================

# Download Go dependencies
deps:
	@echo "📦 Downloading Go dependencies..."
	go mod download
	@echo "✅ Dependencies downloaded"

# Update Go dependencies
deps-update:
	@echo "📦 Updating Go dependencies..."
	go get -u ./...
	go mod tidy
	@echo "✅ Dependencies updated"

# Install frontend dependencies
deps-frontend:
	@echo "📦 Installing frontend dependencies..."
	cd web && npm install
	@echo "✅ Frontend dependencies installed"

deploy-build:
	./scripts/deploy/build.sh

# =============================================================================
# Local CI & delivery（送测固件；宿主无 Go，go 门禁走 docker golang:1.25-alpine）
# =============================================================================

# 本地完整门禁：回归 + 构建 + 镜像构建（候选 push 前必须全绿）
ci-local:
	@echo "🧪 [1/6] Backend tests (docker golang:1.25-alpine)..."
	$(GO) test -count=1 ./...
	@echo "🧪 [2/6] Frontend tests..."
	cd web && npm run test
	@echo "🔨 [3/6] Backend build..."
	$(GO) build -o nofx .
	@echo "🔨 [4/6] Frontend build (tsc + vite)..."
	cd web && npm run build
	@echo "🔎 [5/6] Infra check (dockerignore / compose / healthcheck / build context)..."
	$(MAKE) infra-check
	@echo "🐳 [6/6] Docker images build (nofx-ci:<sha>，不覆盖送测栈镜像 tag)..."
	@set -e; \
	SHA=$$(git rev-parse --short HEAD); \
	PROTO=$$(sed -n 's/^const ProtocolVersion = "\(.*\)"$$/\1/p' harness/protocol.go); \
	docker build -f docker/Dockerfile.backend -t nofx-ci-backend:$$SHA \
		--build-arg GOPROXY=https://goproxy.cn,direct \
		--build-arg HARNESS_PROTOCOL_VERSION="$${PROTO:-1}" \
		--build-arg NOFX_STORAGE_SCHEMA=1 \
		--build-arg BUILD_SHA=$$(git rev-parse HEAD) . ; \
	docker build -f docker/Dockerfile.frontend -t nofx-ci-frontend:$$SHA . ; \
	$(MAKE) deploy-build && $(DEPLOY) image check --image nofx-ci-backend:$$SHA ; \
	docker rmi nofx-ci-backend:$$SHA nofx-ci-frontend:$$SHA >/dev/null
	@echo "✅ ci-local passed"

# 送测启动：在固定容器 nofx-dev-offline / nofx-dev-offline-backend 上重建（数据卷沿用），
# 迁移随启动执行；后端无宿主端口，健康检查走前端 nginx 代理
up:
	$(COMPOSE_DEV) build --build-arg GOPROXY=https://goproxy.cn,direct
	$(COMPOSE_DEV) up -d
	@echo "⏳ Waiting for services (startup runs DB migrations)..."
	sleep 15
	$(COMPOSE_DEV) ps
	@echo "❤️ Backend health via frontend proxy..."
	curl -sf "http://127.0.0.1:$(NOFX_FRONTEND_PORT)/api/health" > /dev/null && echo "backend OK"
	@echo "❤️ Frontend entry (http://127.0.0.1:$(NOFX_FRONTEND_PORT))..."
	curl -sf "http://127.0.0.1:$(NOFX_FRONTEND_PORT)/" > /dev/null && echo "frontend OK"
	@echo "❤️ Waiting for container health (image HEALTHCHECK)..."
	@for i in $$(seq 1 45); do \
		B=$$($(COMPOSE_DEV) ps -q nofx | xargs docker inspect -f '{{.State.Health.Status}}' 2>/dev/null || true); \
		H=$$($(COMPOSE_DEV) ps -q nofx-harness | xargs docker inspect -f '{{.State.Health.Status}}' 2>/dev/null || true); \
		F=$$($(COMPOSE_DEV) ps -q nofx-frontend | xargs docker inspect -f '{{.State.Health.Status}}' 2>/dev/null || true); \
		if test "$$B" = "healthy" && test "$$H" = "healthy" && test "$$F" = "healthy"; then break; fi; \
		sleep 2; \
	done; \
	B=$$($(COMPOSE_DEV) ps -q nofx | xargs docker inspect -f '{{.State.Health.Status}}' 2>/dev/null || true); \
	H=$$($(COMPOSE_DEV) ps -q nofx-harness | xargs docker inspect -f '{{.State.Health.Status}}' 2>/dev/null || true); \
	F=$$($(COMPOSE_DEV) ps -q nofx-frontend | xargs docker inspect -f '{{.State.Health.Status}}' 2>/dev/null || true); \
	test "$$B" = "healthy" && test "$$H" = "healthy" && test "$$F" = "healthy" || { echo "❌ 容器未 healthy: nofx=$${B:-unknown} harness=$${H:-unknown} frontend=$${F:-unknown}"; $(COMPOSE_DEV) ps; exit 1; }
	@echo "✅ up completed (containers healthy)"

# =============================================================================
# 主栈重建（合入 main 并推送后执行；D16）
# - 构建上下文来自 git archive 的干净检出，不读取工作区（本地状态/密钥/数据库不进入镜像）
# - 镜像 tag 同步候选 SHA；重建后等待 HTTP 与容器健康。D9 取消运行人数与
#   自动恢复日志门槛：运行意愿由恢复路径核对，重建本身不要求停机。
# =============================================================================
main-stack:
	@set -e; set -o pipefail; \
	MAIN_DIR="$${MAIN_STACK_DIR:-$(MAIN_STACK_DIR)}"; \
	COMPOSE="$${MAIN_STACK_COMPOSE:-$(MAIN_STACK_COMPOSE)}"; \
	PORT="$${MAIN_STACK_FRONTEND_PORT:-$(MAIN_STACK_FRONTEND_PORT)}"; \
	SHA="$${MAIN_STACK_SHA:-$(MAIN_STACK_SHA)}"; \
	if test -z "$$SHA"; then SHA=$$(git -C "$$MAIN_DIR" rev-parse --short HEAD); fi; \
	test -n "$$SHA" || { echo "❌ 无法确定候选 SHA"; exit 1; }; \
	test -f "$$COMPOSE" || { echo "❌ 缺少主栈 compose: $$COMPOSE"; exit 1; }; \
	git -C "$$MAIN_DIR" cat-file -e "$$SHA^{commit}" || { echo "❌ 提交不存在: $$SHA"; exit 1; }; \
	echo "🔨 从干净检出构建主栈 $$SHA ..."; \
	TMP=$$(mktemp -d); trap 'rm -rf "$$TMP"' EXIT INT TERM; \
	git -C "$$MAIN_DIR" archive "$$SHA" | tar -x -C "$$TMP"; \
	PROTO=$$(sed -n 's/^const ProtocolVersion = "\(.*\)"$$/\1/p' "$$TMP/harness/protocol.go"); \
	docker build -f "$$TMP/docker/Dockerfile.backend" -t "nofx-local/backend:$$SHA" \
		--build-arg GOPROXY=https://goproxy.cn,direct \
		--build-arg HARNESS_PROTOCOL_VERSION="$${PROTO:-1}" \
		--build-arg NOFX_STORAGE_SCHEMA=1 \
		--build-arg BUILD_SHA="$$(git -C "$$MAIN_DIR" rev-parse "$$SHA")" "$$TMP"; \
	docker build -f "$$TMP/docker/Dockerfile.frontend" -t "nofx-local/frontend:$$SHA" "$$TMP"; \
	sed -i.bak -E "s#(image: nofx-local/backend:).*#\1$$SHA#; s#(image: nofx-local/frontend:).*#\1$$SHA#" "$$COMPOSE"; \
	grep -q "image: nofx-local/backend:$$SHA" "$$COMPOSE" || { echo "❌ backend 镜像 tag 未写入 $$COMPOSE"; exit 1; }; \
	grep -q "image: nofx-local/frontend:$$SHA" "$$COMPOSE" || { echo "❌ frontend 镜像 tag 未写入 $$COMPOSE"; exit 1; }; \
	docker compose -f "$$COMPOSE" config -q; \
	rm -f "$$COMPOSE.bak"; \
	docker compose -f "$$COMPOSE" up -d; \
	echo "⏳ 等待主栈健康检查..."; \
	OK=""; \
	for i in $$(seq 1 60); do \
		if curl -sf --max-time 5 "http://127.0.0.1:$$PORT/api/health" >/dev/null && curl -sf --max-time 5 "http://127.0.0.1:$$PORT/" >/dev/null; then OK=1; break; fi; \
		sleep 2; \
	done; \
	test -n "$$OK" || { echo "❌ 主栈 HTTP 健康检查超时（$${PORT}）"; docker compose -f "$$COMPOSE" ps; exit 1; }; \
	SERVICES=$$(docker compose -f "$$COMPOSE" config --services) || { echo "❌ 无法取得主栈服务列表"; exit 1; }; \
	test -n "$$SERVICES" || { echo "❌ 主栈服务列表为空"; exit 1; }; \
	for svc in $$SERVICES; do \
		HEALTHY=""; STATUS=""; \
		for i in $$(seq 1 45); do \
			CID=$$(docker compose -f "$$COMPOSE" ps -q "$$svc"); \
			STATUS=$$(docker inspect -f '{{.State.Health.Status}}' "$$CID" 2>/dev/null || true); \
			if test "$$STATUS" = "healthy"; then HEALTHY=1; break; fi; \
			sleep 2; \
		done; \
		test -n "$$HEALTHY" || { echo "❌ 容器 $$svc 未达到 healthy（当前: $${STATUS:-unknown}）"; docker compose -f "$$COMPOSE" ps; exit 1; }; \
	done; \
	echo "✅ 主栈已重建到 $${SHA}（http://127.0.0.1:$${PORT}），容器 healthy"

# =============================================================================
# 单服务更新（AC-03）
# 只构建、改标签并重建 SERVICE，其他容器 ID 由部署工具逐项比对。协议或存储
# 标签变化时拒绝，除非 NOFX_UPDATE_COORDINATED=1 明确整栈协调更新；目标服务的宿主
# 端口变化同样拒绝，除非 NOFX_UPDATE_EXPECT_PORT_CHANGE=1 明确换端口。
#   make update-service SERVICE=harness NOFX_UPDATE_STACK=iso
#   make update-service SERVICE=harness NOFX_UPDATE_STACK=main NOFX_UPDATE_NO_BUILD=1
#   make update-service SERVICE=nofx NOFX_UPDATE_STACK=dev-offline
#   make update-service SERVICE=frontend NOFX_UPDATE_STACK=main NOFX_UPDATE_NO_BUILD=1
# =============================================================================
update-service:
	@set -e; set -o pipefail; \
	test -n "$(SERVICE)" || { echo "❌ 用法: make update-service SERVICE=nofx|nofx-frontend|nofx-harness|harness NOFX_UPDATE_STACK=main|dev-offline|iso"; exit 2; }; \
	SHA="$(NOFX_UPDATE_SHA)"; REVISION="$$(git rev-parse HEAD)"; \
	case "$(NOFX_UPDATE_STACK)" in \
		main) FILES="$(MAIN_STACK_COMPOSE)"; PROJECT=nofx; DEFAULT_IMAGE="nofx-local/backend:$$SHA"; NO_BUILD=1 ;; \
		dev-offline) FILES="docker-compose.yml,$(NOFX_DEV_OVERRIDE)"; PROJECT=nofx-dev-offline; DEFAULT_IMAGE="nofx-local/backend:$$SHA"; export BUILD_SHA="$${BUILD_SHA:-$$REVISION}" ;; \
		iso) FILES="docker-compose.isolated.yml"; PROJECT="nofx-iso-$${NOFX_ISO_TICKET:-20}"; DEFAULT_IMAGE="nofx-iso-$${NOFX_ISO_TICKET:-20}-backend:$${NOFX_ISO_IMAGE_TAG:-dev}"; \
			export NOFX_ISO_TICKET="$${NOFX_ISO_TICKET:-20}" NOFX_ISO_PROJECT="$$PROJECT" NOFX_ISO_PORT_BASE="$${NOFX_ISO_PORT_BASE:-18880}"; \
			eval "$$(NOFX_ISO_TICKET="$$NOFX_ISO_TICKET" NOFX_ISO_PROJECT="$$PROJECT" NOFX_ISO_PORT_BASE="$$NOFX_ISO_PORT_BASE" \
				sh -c '. "$$0"; export -p' scripts/iso/common.sh | grep '^export NOFX_ISO_')"; \
			export NOFX_ISO_BUILD_SHA="$${NOFX_ISO_BUILD_SHA:-$$REVISION}" ;; \
		*) echo "❌ 未知 STACK=$(NOFX_UPDATE_STACK)"; exit 2 ;; \
	esac; \
	case "$(SERVICE)" in \
		nofx-frontend|frontend) DEFAULT_IMAGE="$${DEFAULT_IMAGE/backend/frontend}" ;; \
	esac; \
	IMAGE="$(NOFX_UPDATE_IMAGE)"; \
	if test -z "$$IMAGE"; then IMAGE="$$DEFAULT_IMAGE"; fi; \
	EVIDENCE="scratch/update-$$(date -u +%Y%m%dT%H%M%SZ)-$(NOFX_UPDATE_STACK)-$(SERVICE).txt"; \
	ARGS="--compose-files $$FILES --project $$PROJECT --service $(SERVICE) --new-image $$IMAGE --evidence $$EVIDENCE"; \
	if test -n "$(NOFX_UPDATE_COORDINATED)"; then ARGS="$$ARGS --coordinated"; fi; \
	if test -n "$(NOFX_UPDATE_EXPECT_PORT_CHANGE)"; then ARGS="$$ARGS --expect-port-change"; fi; \
	if test -n "$(NOFX_UPDATE_NO_BUILD)$$NO_BUILD"; then ARGS="$$ARGS --no-build"; fi; \
	$(MAKE) deploy-build && $(DEPLOY) update-service $$ARGS

# =============================================================================
# 基础设施卫生检查（不启动/停止容器、不写业务数据）
# =============================================================================
infra-check:
	@set -e; set -o pipefail; \
	echo "🔎 [1/9] .dockerignore 必需条目..."; \
	for p in '.nofx-local/' 'scratch/' '.env' 'data/' 'web/node_modules/' 'certs/' '*.key' '*.pem' 'docker/deploy/'; do \
		grep -qx "$$p" .dockerignore || { echo "❌ .dockerignore 缺少 $$p"; exit 1; }; \
	done; \
	echo "🔎 [2/9] compose 配置解析（基础/生产/稳定/隔离）..."; \
	for f in docker-compose.yml docker-compose.prod.yml docker-compose.stable.yml docker-compose.isolated.yml; do \
		docker compose -f "$$f" config --no-env-resolution -q || { echo "❌ $$f 解析失败"; exit 1; }; \
	done; \
	if test -f .nofx-local/compose.yml; then docker compose -f .nofx-local/compose.yml config --no-env-resolution -q; fi; \
	echo "🔎 [3/9] 三服务契约（Harness 无宿主端口、不挂 .env/业务卷/锁卷）..."; \
	$(MAKE) deploy-build && $(DEPLOY) compose check --files docker-compose.yml,docker-compose.prod.yml,docker-compose.stable.yml,docker-compose.isolated.yml; \
	echo "🔎 [4/9] 前端健康检查单份且探测 127.0.0.1..."; \
	if sed -n '/^  nofx-frontend:/,/^[a-zA-Z]/p' docker-compose.yml | grep -q 'healthcheck:'; then \
		echo "❌ docker-compose.yml 仍重复声明前端健康检查"; exit 1; \
	fi; \
	awk '/^HEALTHCHECK/{f=1} f&&/CMD/{print; exit}' docker/Dockerfile.frontend | grep -q 'http://127.0.0.1/health' || { echo "❌ Dockerfile.frontend 的 HEALTHCHECK 必须存在并探测 127.0.0.1（musl 将 localhost 解析为 ::1）"; exit 1; }; \
	if test -f .nofx-local/compose.yml; then \
		for svc in nofx frontend harness; do \
			docker compose -f .nofx-local/compose.yml config --no-env-resolution --services | grep -qx "$$svc" || { echo "❌ 主栈 compose 应包含服务 $${svc}"; exit 1; }; \
		done; \
	fi; \
	echo "🔎 [5/9] 构建上下文不含本地文件（标记目录实测）..."; \
	TMP=$$(mktemp -d); trap 'rm -rf "$$TMP"' EXIT INT TERM; \
	cp .dockerignore "$$TMP/.dockerignore"; \
	mkdir -p "$$TMP/.nofx-local" "$$TMP/scratch" "$$TMP/data" "$$TMP/certs"; \
	touch "$$TMP/.env" "$$TMP/.nofx-local/marker" "$$TMP/scratch/marker" "$$TMP/data/marker" "$$TMP/keep.txt" "$$TMP/certs/backend.key" "$$TMP/certs/backend.crt"; \
	printf 'FROM alpine:latest\nCOPY . /ctx\nRUN test -e /ctx/keep.txt && test ! -e /ctx/.nofx-local && test ! -e /ctx/scratch && test ! -e /ctx/.env && test ! -e /ctx/data && test ! -e /ctx/certs\n' > "$$TMP/Dockerfile"; \
	docker build -q -f "$$TMP/Dockerfile" -t nofx-context-check:tmp "$$TMP" >/dev/null; \
	docker rmi -f nofx-context-check:tmp >/dev/null; \
	echo "🔎 [6/9] 停机门槛零命中（D9：运行人数与自动恢复日志不再拦截部署）..."; \
	if grep -rnE 'check_runnin[g]|is_runnin[g]=1|运行中的 trade[r] 数量|Auto-starting trade[r]|Trader auto-started successfull[y]' Makefile scripts docker 2>/dev/null; then \
		echo "❌ 部署脚本仍有交易员停机门槛"; exit 1; \
	fi; \
	echo "🔎 [7/9] 仓外 Compose 模板渲染到临时目录并通过 compose config..."; \
	$(DEPLOY) compose render --out "$$TMP/render" --sha infra-check \
		--cert-dir /tmp/nofx-main-certs --dev-cert-dir /tmp/nofx-dev-certs \
		--env-file /tmp/nofx-main.env --dev-env-file /tmp/nofx-dev.env \
		--main-data-dir /tmp/nofx-main-data; \
	echo "🔎 [8/9] 部署检查自测（受限/失败/缺失/无效汇总均判非成功）..."; \
	$(DEPLOY) self-test; \
	echo "🔎 [9/9] Makefile 目标可解析..."; \
	make -n main-stack >/dev/null; \
	echo "✅ infra-check passed"
