# ccs build/release helpers.
# CGO is mandatory (DuckDB native lib is statically linked); never set CGO_ENABLED=0,
# and never cross-compile (Go disables CGO when cross-compiling, breaking the driver).

BINARY  := ccs
GOOS    ?= $(shell go env GOOS)
GOARCH  ?= $(shell go env GOARCH)
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -s -w -X main.version=$(VERSION)

.PHONY: build test vet dist clean

# Build ./ccs for the host architecture.
build:
	CGO_ENABLED=1 go build -trimpath -ldflags '$(LDFLAGS)' -o $(BINARY) .

# Run the full test suite.
test:
	go test ./...

# Static checks: go vet + gofmt cleanliness.
vet:
	go vet ./...
	@test -z "$$(gofmt -l .)" || { echo "gofmt needed in:"; gofmt -l .; exit 1; }

# Build a release binary into dist/ for the *native* arch (CGO blocks cross-compile).
# CI calls this once per native runner; the filename records the arch it was built on.
dist:
	mkdir -p dist
	CGO_ENABLED=1 go build -trimpath -ldflags '$(LDFLAGS)' -o dist/$(BINARY)-$(GOOS)-$(GOARCH) .

clean:
	rm -f $(BINARY)
	rm -rf dist
