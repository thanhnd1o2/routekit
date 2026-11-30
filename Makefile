GO ?= go

.PHONY: fmt test vet build
fmt:
	$(GO) fmt ./...
test:
	$(GO) test ./...
vet:
	$(GO) vet ./...
build:
	$(GO) build -o routekit ./cmd/routekit
