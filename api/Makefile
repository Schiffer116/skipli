.PHONY: build run dev install-cli test fmt vet clean

run dev: export AWS_PROFILE ?= lambda-role
run dev: export AWS_REGION ?= $(shell terraform -chdir=../infra output -raw region)
run dev: export TABLE_NAME ?= Skipli
run dev: export USER_POOL_ID ?= $(shell terraform -chdir=../infra output -raw user_pool_id)
run dev: export USER_POOL_CLIENT_ID ?= $(shell terraform -chdir=../infra output -raw user_pool_client_id)

build:
	GOOS=linux GOARCH=arm64 CGO_ENABLED=0 \
	go build -tags lambda.norpc -trimpath -ldflags="-s -w" \
			 -o "bin/bootstrap" ./cmd/skipli

run:
	go run ./cmd/skipli

dev:
	find . -name '*.go' | entr -rcn go run ./cmd/skipli

install-cli:
	go install ./cmd/skipli-cli

# The second run keeps the other way to read a board working (BOARD_DECODER). The
# others keep boards in memory (BOARD_MEMORY), in the server's store, in a store
# that holds bytes, in check mode, and in a store that fails every third call.
test:
	go test ./...
	BOARD_DECODER=sdk go test -count=1 ./internal/board ./internal/server
	TEST_BOARD_COPIES=map go test -count=1 ./internal/server
	TEST_BOARD_COPIES=serialized go test -count=1 ./internal/server
	TEST_BOARD_COPIES=check go test -count=1 ./internal/server
	TEST_BOARD_COPIES=unreliable go test -count=1 ./internal/server

fmt:
	go fmt ./...

vet:
	go vet ./...

clean:
	rm -rf bin
