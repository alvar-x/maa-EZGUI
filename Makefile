export PATH := $(HOME)/.local/bin:$(PATH)
VERSION ?= $(shell git describe --tags --always --dirty)
COMMIT := $(shell git rev-parse HEAD)
ARCH ?= $(shell go env GOARCH)
export VERSION COMMIT ARCH
.PHONY: web test build verify-gate deploy rollback check-version doctor
doctor:
	go run ./cmd/maa-ezgui doctor
check-version:
	@python3 -c 'import os, re, sys; v = os.environ["VERSION"]; sys.exit(0 if re.fullmatch(r"[A-Za-z0-9][A-Za-z0-9._-]*", v) else 1)'
web:
	pnpm --dir web run typecheck
	pnpm --dir web run build
test:
	go vet ./...
	go test -race ./...
build: check-version web
	mkdir -p dist
	CGO_ENABLED=0 GOOS=linux GOARCH="$$ARCH" go build -trimpath -ldflags "-X main.version=$$VERSION -X main.commit=$$COMMIT" -o dist/maa-ezgui ./cmd/maa-ezgui
	cd dist && sha256sum maa-ezgui > maa-ezgui.sha256
	@python3 -c 'import json, os, pathlib; sha = pathlib.Path("dist/maa-ezgui.sha256").read_text().split()[0]; pathlib.Path("dist/manifest.json").write_text(json.dumps({"version": os.environ["VERSION"], "commit": os.environ["COMMIT"], "arch": os.environ["ARCH"], "sha256": sha}, separators=(",", ":")) + "\n")'
verify-gate: test
	python3 -I -B deploy/test_installers.py
	python3 -I -B deploy/test_panel_update_helper.py
	bash deploy/verify-schemas.sh
	go test -count=1 -race ./internal/acceptance
deploy: check-version
	@test "$(CONFIRM_DEPLOY)" = 1 || (echo 'Set CONFIRM_DEPLOY=1' >&2; exit 1)
	HOST="$(HOST)" CONFIRM_DEPLOY=1 bash deploy/deploy.sh
rollback:
	@test "$(CONFIRM_DEPLOY)" = 1 || (echo 'Set CONFIRM_DEPLOY=1' >&2; exit 1)
	HOST="$(HOST)" CONFIRM_DEPLOY=1 bash deploy/deploy.sh rollback

# Build web once before packaging multiple architectures.
RELEASE_FILES := README.md assets/icon.svg docs/TROUBLESHOOTING.md docs/COMPATIBILITY.md \
	deploy/pve-setup.sh deploy/pve-rollback.sh deploy/binder.py deploy/bootstrap.sh deploy/bootstrap-rollback.sh deploy/install.sh deploy/doctor.sh deploy/deploy.sh deploy/backup-db.sh \
	deploy/docker-compose.yml deploy/.env.example deploy/Dockerfile.ws-scrcpy \
	deploy/maa-ezgui-docker-helper.sh deploy/maa-ezgui-panel-update-helper.sh deploy/sudoers.d-maa-ezgui deploy/maa-ezgui.service \
	deploy/README.md

.PHONY: release-bundle
web/dist/index.html: web/index.html web/package.json web/pnpm-lock.yaml web/vite.config.ts $(shell find web/src web/public -type f)
	$(MAKE) web

release-bundle: check-version web/dist/index.html
	@test "$$ARCH" = amd64 || test "$$ARCH" = arm64
	mkdir -p dist/release
	@set -eu; stage=$$(mktemp -d dist/.bundle.XXXXXXXX); trap 'rm -rf -- "$$stage"' EXIT; \
		CGO_ENABLED=0 GOOS=linux GOARCH="$$ARCH" go build -trimpath \
			-ldflags "-X main.version=$$VERSION -X main.commit=$$COMMIT" -o "$$stage/maa-ezgui" ./cmd/maa-ezgui; \
		tar -czf "dist/release/maa-ezgui-linux-$$ARCH.tar.gz" $(RELEASE_FILES) -C "$$stage" maa-ezgui
	install -m 0755 deploy/bootstrap.sh deploy/bootstrap-rollback.sh deploy/pve-setup.sh deploy/pve-rollback.sh dist/release/
	install -m 0644 deploy/binder.py dist/release/

.PHONY: release-archive
release-archive:
	$(MAKE) release-bundle ARCH=amd64
	$(MAKE) release-bundle ARCH=arm64
	cd dist/release && sha256sum maa-ezgui-linux-amd64.tar.gz maa-ezgui-linux-arm64.tar.gz bootstrap.sh bootstrap-rollback.sh pve-setup.sh pve-rollback.sh binder.py > SHA256SUMS
