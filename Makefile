# Valkyrie build and test entry points. Everything runs in temp folders.

.PHONY: build ui api test test-go test-web e2e e2e-all check release release-check smoke volumes-macos

VERSION ?= dev

build: ui
	CGO_ENABLED=0 go build -trimpath -ldflags "-X main.version=$(VERSION)" -o valkyrie ./cmd/valkyrie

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

# Chromium only. e2e-all adds Firefox and WebKit (npx playwright install firefox webkit).
e2e:
	cd web && npx playwright test --project=chromium

e2e-all:
	cd web && npx playwright test

check: test e2e

# Cross-compiled archives and SHA256SUMS in dist-release/. Nothing is published.
release: ui
	rm -rf dist-release
	go run ./tools/release build -version $(VERSION) -out dist-release

# Builds twice and checks that the archives are identical.
release-check: ui
	rm -rf dist-release dist-release-2
	go run ./tools/release build -version $(VERSION) -out dist-release
	go run ./tools/release build -version $(VERSION) -out dist-release-2
	diff dist-release/SHA256SUMS dist-release-2/SHA256SUMS
	@echo "reproducible"

# Runs this machine's release binary once: --version and one serve (after make release).
smoke:
	go run ./tools/release smoke -version $(VERSION) -bin dist-release/valkyrie_$(VERSION)_$$(go env GOOS)_$$(go env GOARCH)/valkyrie$$(go env GOEXE)

# FAT32 and exFAT tests on disk images in .volumes/ (macOS: hdiutil, no sudo).
volumes-macos:
	tools/ci/volumes-macos.sh up .volumes > .volumes.env
	env $$(tail -1 .volumes.env) VALKYRIE_REQUIRE_VOLUMES=1 go test -count=1 -v -run 'TestOnVolumes|TestTokenFileOnVolumes' ./internal/apply ./internal/server; \
	  status=$$?; tools/ci/volumes-macos.sh down .volumes; exit $$status
