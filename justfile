# List available recipes
default:
    @just --list

# Build the tmux-agents binary
build:
    CGO_ENABLED=0 go build -o bin/tmux-agents ./cmd/tmux-agents

# Install tmux-agents into GOPATH/bin
install:
    CGO_ENABLED=0 go install ./cmd/tmux-agents

# Run all tests
test *args:
    CGO_ENABLED=0 go test {{args}} ./...

# Run tests with the race detector
test-race *args:
    GORACE=atexit_sleep_ms=0 go test -race {{args}} ./...

# Update golden snapshot files
test-update:
    CGO_ENABLED=0 go test ./... -update

# Run go vet
vet:
    CGO_ENABLED=0 go vet ./...

# Format Go source files
fmt:
    gofmt -w .

# Check formatting without modifying files
fmt-check:
    @test -z "$(gofmt -l .)" || (echo "Unformatted files:"; gofmt -l .; exit 1)

# Check go.mod and go.sum are tidy
tidy-check:
    go mod tidy -diff

# Run golangci-lint (if installed)
lint:
    golangci-lint run ./...

# Run formatting, vet, tests, and build
check: fmt-check vet test build

# Run tmux-agents with arguments
run *args:
    go run ./cmd/tmux-agents {{args}}

# Remove build artifacts
clean:
    rm -rf bin/

# Re-record the README demo GIF with real agents (needs asciinema, agg, claude, codex, agy)
demo:
    demo/record.sh
