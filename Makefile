# Valkyrie build and test entry points. Everything runs in temp folders.

.PHONY: build ui api test test-go test-web e2e check

build: ui
	CGO_ENABLED=0 go build -o valkyrie ./cmd/valkyrie

ui:
	cd web && npm ci && npx vite build

api:
	cd web && npm run gen:api

test: test-go test-web

test-go:
	go vet ./...
	go test -race ./...

test-web:
	cd web && npm run check:api && npx tsc -b && npx vitest run

e2e:
	cd web && npx playwright test

check: test e2e
