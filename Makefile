# testdb and webui are not counted in coverage
COVERPKG = $(shell go list ./internal/... | grep -v -e /internal/testdb -e /internal/webui | paste -sd, -)

.PHONY: dev test web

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
