# testdb, webui and the fake mail and s3 servers are not counted in coverage
COVERPKG = $(shell go list ./internal/... | grep -v -e /internal/testdb -e /internal/webui -e /internal/mail/mailtest -e /internal/file/s3test | paste -sd, -)

.PHONY: dev test vuln web release tidy committed go.work

dev:
	go run ./cmd/chat

test:
	go test -race -coverpkg=$(COVERPKG) -coverprofile=cover.out ./...
	@go tool cover -func=cover.out | awk '/^total:/ { print "coverage " $$3; if ($$3+0 < 90) { print "coverage is below 90%"; exit 1 } }'

# known vulnerabilities in code both builds actually call; fails on a hit.
# built with our toolchain, an older one cannot load the go1.27 code
vuln: go.work
	GOTOOLCHAIN=$$(go env GOVERSION) go run golang.org/x/vuln/cmd/govulncheck@latest ./...
	GOTOOLCHAIN=$$(go env GOVERSION) go run golang.org/x/vuln/cmd/govulncheck@latest -tags pro ./...

# builds web/ into internal/webui/dist, which the binary embeds; do not commit the result
web:
	cd web && npm ci && npm run build

# joins ../budgie-cloud, which has the closed Pro module in pro/; not in git. The toolchain line keeps
# workspace builds on go.mod's toolchain. Phony, so a release always writes it fresh.
go.work:
	printf 'go 1.26.0\n\ntoolchain go1.27.4\n\nuse (\n\t.\n\t../budgie-cloud\n)\n' > go.work

# go mod tidy reads every build tag and would look for the closed module online
tidy:
	mv cmd/chat/pro.go cmd/chat/pro.go.off
	GOWORK=off go mod tidy; s=$$?; mv cmd/chat/pro.go.off cmd/chat/pro.go; exit $$s

# static linux binaries with the web client inside: dist/ is the open build for GitHub,
# dist/pro/ has Pro inside and goes only to budgie-cloud. Each SHA256SUMS starts with
# the version and is signed with the offline release key; budgie upgrade checks both.
# Pro comes from ../budgie-cloud/pro through go.work; a release without it must not happen.
# Only that package may go in: the rest of budgie-cloud is the service, not the binary.
#   make release VERSION=1.2.3 RELEASE_KEY=/safe/place/release.key
PRO_REV = $(shell git -C ../budgie-cloud log -1 --format=%h -- pro 2>/dev/null)

# a release is built from commits only; untracked files (.claude/) and the web
# build that make web writes do not count
committed:
	@test -z "$$(git status --porcelain --untracked-files=no -- . ':!internal/webui/dist')" || (echo "chat-backend has uncommitted changes" && exit 1)

release: committed vuln web go.work
	@echo "$(VERSION)" | grep -qE '^[0-9]+\.[0-9]+\.[0-9]+$$' || (echo "usage: make release VERSION=1.2.3 RELEASE_KEY=<file>" && exit 1)
	@test -f "$(RELEASE_KEY)" || (echo "usage: make release VERSION=1.2.3 RELEASE_KEY=<file>" && exit 1)
	@test -z "$$(git -C ../budgie-cloud status --porcelain -- pro)" || (echo "budgie-cloud/pro has uncommitted changes" && exit 1)
	@! go list -deps -tags pro ./cmd/chat | grep budgie-cloud/ | grep -v 'budgie-cloud/pro$$' || (echo "the pro build pulls in budgie-cloud packages other than pro" && exit 1)
	@! grep -q EeQdQu+LuEB2W6iB0fOG+FQEKF+l7L5vmV4meAnD8XM= ../budgie-cloud/pro/license.go || (echo "budgie-cloud/pro still has the development license key" && exit 1)
	@! grep -q hheTXjlpQGImTlAly/puvu3HGhh5ybhFrOgvQBS2AEk= cmd/chat/upgrade.go || (echo "cmd/chat/upgrade.go still has the development release key" && exit 1)
	go test github.com/budgiechat/budgie-cloud/pro/...
	rm -rf dist && mkdir -p dist/pro
	for a in amd64 arm64 armv7 armv6; do \
		case $$a in armv*) goarch=arm goarm=$${a#armv} ;; *) goarch=$$a goarm= ;; esac; \
		GOOS=linux GOARCH=$$goarch GOARM=$$goarm CGO_ENABLED=0 go build -trimpath -ldflags="-s -w -X main.version=$(VERSION)" -o dist/budgie-linux-$$a ./cmd/chat || exit 1; \
		GOOS=linux GOARCH=$$goarch GOARM=$$goarm CGO_ENABLED=0 go build -tags pro -trimpath -ldflags="-s -w -X main.version=$(VERSION) -X main.proRevision=$(PRO_REV)" -o dist/pro/budgie-linux-$$a ./cmd/chat || exit 1; \
	done
	cp install.sh dist/
	cd dist && (echo "version $(VERSION)" && shasum -a 256 budgie-linux-*) > SHA256SUMS
	cd dist/pro && (echo "version $(VERSION)" && shasum -a 256 budgie-linux-*) > SHA256SUMS
	go run ./cmd/release-sign -key "$(RELEASE_KEY)" dist/SHA256SUMS dist/pro/SHA256SUMS
