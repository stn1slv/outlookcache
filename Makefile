VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
CMD := outlookcache
BIN := bin/$(CMD)
FUZZTIME ?= 30s

.PHONY: setup test lint format build run clean upgrade-deps vulncheck nonet notices fuzz

setup: ## Download dependencies and tools
	go mod download

upgrade-deps: ## Update dependencies and pinned tools
	go get -u ./... tool
	go mod tidy

test: ## Run the unit tests
	go test -race ./...

fuzz: ## Run every fuzz test, for example: make fuzz FUZZTIME=5m
	./scripts/fuzz.sh $(FUZZTIME)

lint: ## Run the linters and check formatting
	go tool golangci-lint run ./...
	@out="$$(go tool gofumpt -extra -l .)" && if [ -n "$$out" ]; then echo "Run 'make format' for:"; echo "$$out"; exit 1; fi

vulncheck: ## Check for known vulnerabilities
	go tool govulncheck ./...

nonet: ## Check that no package of this project imports network code
	./scripts/check-no-network.sh

notices: ## Write the licenses of the linked modules into THIRD_PARTY_NOTICES.md
	./scripts/third-party-notices.sh

format: ## Format the code
	go tool gofumpt -extra -w .

build: ## Build the binary into bin/
	CGO_ENABLED=0 GOFLAGS=-trimpath go build -ldflags="-s -w -X main.version=$(VERSION)" -o $(BIN) ./cmd/$(CMD)

run: build ## Build and run, for example: make run ARGS="folders"
	./$(BIN) $(ARGS)

clean: ## Remove build output
	rm -rf bin
