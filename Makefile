.PHONY: build frontend backend dev-backend dev-frontend test test-codex-queue clean

# Go embeds web/dist, so even parallel builds must finish Vite first.
build: frontend
	$(MAKE) backend

frontend:
	cd web && npm ci && npm run build

backend:
	go build -o bin/kamacu ./cmd/kamacu

test:
	@if command -v codex >/dev/null 2>&1; then $(MAKE) test-codex-queue; \
	else echo "Skipping Codex queue test (codex missing from PATH)"; fi
	go test -skip '^TestCodexQueueCLI$$' ./...

# An installed CLI can change without invalidating the Go test cache.
test-codex-queue:
	KAMACU_CODEX_TEST=1 go test -count=1 -run '^TestCodexQueueCLI$$' ./internal/monitor

dev-backend:
	go run ./cmd/kamacu serve

dev-frontend:
	cd web && npm run dev

clean:
	rm -rf bin web/dist/assets
