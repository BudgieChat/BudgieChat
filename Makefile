# testdb and webui are not counted in coverage
COVERPKG = $(shell go list ./internal/... | grep -v -e /internal/testdb -e /internal/webui | paste -sd, -)

.PHONY: dev test web release tidy

dev:
	go run ./cmd/chat

test:
	go test -race -coverpkg=$(COVERPKG) -coverprofile=cover.out ./...
	@go tool cover -func=cover.out | awk '/^total:/ { print "coverage " $$3; if ($$3+0 < 90) { print "coverage is below 90%"; exit 1 } }'

# builds ../chat-web into the binary; do not commit the result
web:
	cd ../chat-web && npm ci && npm run build
	rm -rf internal/webui/dist
	cp -R ../chat-web/dist internal/webui/dist

# joins ../chat-pro, the closed Pro module; not in git. The toolchain line keeps
# workspace builds on go.mod's toolchain.
go.work:
	printf 'go 1.26.0\n\ntoolchain go1.27.2\n\nuse (\n\t.\n\t../chat-pro\n)\n' > go.work

# go mod tidy reads every build tag and would look for the closed module online
tidy:
	mv cmd/chat/pro.go cmd/chat/pro.go.off
	GOWORK=off go mod tidy; s=$$?; mv cmd/chat/pro.go.off cmd/chat/pro.go; exit $$s

# static linux binaries with the web client and Pro inside, plus install.sh and checksums.
# Pro comes from ../chat-pro through go.work; a release without it must not happen.
PRO_REV = $(shell git -C ../chat-pro rev-parse --short HEAD 2>/dev/null)

release: web go.work
	@test -z "$$(git -C ../chat-pro status --porcelain)" || (echo "chat-pro has uncommitted changes" && exit 1)
	@! grep -q EeQdQu+LuEB2W6iB0fOG+FQEKF+l7L5vmV4meAnD8XM= ../chat-pro/license.go || (echo "chat-pro still has the development license key" && exit 1)
	go test github.com/budgiechat/budgie-pro/...
	rm -rf dist && mkdir dist
	GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -tags pro -trimpath -ldflags="-s -w -X main.proRevision=$(PRO_REV)" -o dist/budgie-linux-amd64 ./cmd/chat
	GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -tags pro -trimpath -ldflags="-s -w -X main.proRevision=$(PRO_REV)" -o dist/budgie-linux-arm64 ./cmd/chat
	GOOS=linux GOARCH=arm GOARM=7 CGO_ENABLED=0 go build -tags pro -trimpath -ldflags="-s -w -X main.proRevision=$(PRO_REV)" -o dist/budgie-linux-armv7 ./cmd/chat
	GOOS=linux GOARCH=arm GOARM=6 CGO_ENABLED=0 go build -tags pro -trimpath -ldflags="-s -w -X main.proRevision=$(PRO_REV)" -o dist/budgie-linux-armv6 ./cmd/chat
	cp install.sh dist/
	cd dist && shasum -a 256 budgie-linux-* > SHA256SUMS
