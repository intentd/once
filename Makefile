# Version stamping — reads from git; CI injects the same flags.
GIT_VERSION := $(shell git describe --tags --match 'v*' --always 2>/dev/null || echo "dev")
GIT_COMMIT  := $(shell git rev-parse --short HEAD 2>/dev/null || echo "none")
GIT_DATE    := $(shell date -u +"%Y-%m-%dT%H:%M:%SZ")

ONCE_LDFLAGS := -X github.com/intentd/once/cmd/cli.Version=$(GIT_VERSION) \
               -X github.com/intentd/once/cmd/cli.Commit=$(GIT_COMMIT) \
               -X github.com/intentd/once/cmd/cli.Date=$(GIT_DATE)

BINARY_NAME ?= once
OUTPUT_DIR  ?= $(HOME)/.once/bin
ARCH        ?= $(shell go env GOARCH)
IMAGE       ?= ghcr.io/intentd/once:$(patsubst v%,%,$(GIT_VERSION))

export GOWORK := off

.PHONY: build test vet vuln fmt image example

build:
	gofmt -w .
	CGO_ENABLED=0 go build -ldflags "$(ONCE_LDFLAGS)" -o $(OUTPUT_DIR)/$(BINARY_NAME) ./cmd/once
	@echo "✅ once built: successfully"

test:
	go test ./...

vet:
	go vet ./...

# vuln fails on a known vulnerability: govulncheck on the Go code, which
# reports only what the code can reach (the standard library of the Go that
# builds it included), and Trivy on the image, its base and binary, for a
# CRITICAL or HIGH finding that has a fix.
GOVULNCHECK ?= go run golang.org/x/vuln/cmd/govulncheck@v1.11.0
TRIVY ?= trivy
vuln: image
	$(GOVULNCHECK) ./...
	$(TRIVY) image --quiet --scanners vuln --severity CRITICAL,HIGH --ignore-unfixed --exit-code 1 $(IMAGE)

fmt:
	gofmt -w .

# The examples on one local kind cluster, with the jig you have installed
# (github.com/intentd/jig), as one suite (examples/jig.yaml imports each).
# They use the published once image; nothing is built from source.
example:
	jig run examples

# The image, as CI makes it: the binary built first, for this machine's
# architecture, then copied into the image.
image:
	GOOS=linux GOARCH=$(ARCH) CGO_ENABLED=0 go build -trimpath -ldflags "-s -w $(ONCE_LDFLAGS)" -o once-$(ARCH) ./cmd/once
	docker build --platform linux/$(ARCH) -t $(IMAGE) .
	rm -f once-$(ARCH)
