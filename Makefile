VERSION ?= 0.1.0-dev
IMAGE ?= groundwire:$(VERSION)
.PHONY: build run fmt test check image k3s integration browser browser-check

build:
	CGO_ENABLED=0 go build -trimpath -ldflags="-s -w -X main.version=$(VERSION)" -o bin/groundwire ./cmd/groundwire

run:
	go run ./cmd/groundwire serve

browser:
	./packaging/browser/build.sh

browser-check:
	./bin/groundwire-browser-linux-amd64/start --check

fmt:
	gofmt -w cmd internal scripts/sourcecheck.go

test:
	go test -race -count=1 ./...

check:
	test -z "$$(gofmt -l cmd internal scripts/sourcecheck.go)"
	go mod verify
	go vet ./...
	$(MAKE) test

image:
	docker build --build-arg VERSION=$(VERSION) -t $(IMAGE) .

k3s:
	@kubectl kustomize deploy/k3s

.PHONY: k3s-feeds
k3s-feeds:
	@kubectl kustomize deploy/k3s-feeds

integration:
	@test -n "$$GW_TEST_DATABASE_URL" || (echo "set GW_TEST_DATABASE_URL to an isolated pgvector database"; exit 1)
	go test -count=1 -v ./internal/index

.PHONY: smoke
smoke:
	python3 scripts/smoke.py

.PHONY: sourcecheck
sourcecheck:
	go build -o bin/sourcecheck ./scripts
