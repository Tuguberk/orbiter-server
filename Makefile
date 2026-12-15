export PATH := $(CURDIR)/.tools/go/bin:$(PATH)
GOFLAGS ?= -tags libsqlite3
VERSION := 2bf9bdaad3b8721fcc63bc3bf50a0970e389a91e
JOBS ?= 4

.PHONY: all frontend test integration images dev samples run worker check-images
all: frontend orbiter-server

frontend:
	bun install --frozen-lockfile --ignore-scripts
	bun node_modules/typescript/bin/tsc
	bun run build

orbiter-server: $(wildcard *.go examples/*.orb) go.mod go.sum
	go build $(GOFLAGS) -o $@ .

test:
	go vet $(GOFLAGS) ./...
	go test $(GOFLAGS) -count=1 ./...

integration: check-images
	DOCKER_TEST=1 go test $(GOFLAGS) -count=1 -v ./...

check-images:
	@docker image inspect orbiter-engine:pilot orbiter-tex:pilot >/dev/null || (echo 'Build the sandbox images with make images'; exit 1)

.tools/images/source.tar.gz:
	mkdir -p .tools/images
	curl --fail --location --retry 3 --speed-limit 1024 --speed-time 60 https://codeload.github.com/abetten/orbiter/tar.gz/$(VERSION) -o $@.tmp
	gzip -t $@.tmp
	mv $@.tmp $@

images: .tools/images/source.tar.gz
	docker build -f sandbox/Dockerfile --target orbiter --build-arg JOBS=$(JOBS) --label org.opencontainers.image.revision=$(VERSION) -t orbiter-engine:pilot .tools/images
	docker build -f sandbox/Dockerfile --target latex -t orbiter-tex:pilot .tools/images

dev: all check-images
	@export LOCAL_MAIL=1; ./orbiter-server worker & pid=$$!; trap 'kill "$$pid" 2>/dev/null || true' EXIT; ./orbiter-server

samples: orbiter-server
	LOCAL_MAIL=1 ./orbiter-server samples

run: all
	./orbiter-server

worker: orbiter-server check-images
	./orbiter-server worker
