.PHONY: build frontend backend dev-backend dev-frontend test clean

# Go embeds web/dist, so even parallel builds must finish Vite first.
build: frontend
	$(MAKE) backend

frontend:
	cd web && npm ci && npm run build

backend:
	go build -o bin/kamacu ./cmd/kamacu

test:
	go test ./...

dev-backend:
	go run ./cmd/kamacu serve

dev-frontend:
	cd web && npm run dev

clean:
	rm -rf bin web/dist/assets
