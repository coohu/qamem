.PHONY: build test run
build:
	go build -o bin/qamem ./cmd/qamem
test:
	go vet ./... && go test -race -count=1 ./...
run:
	go run ./cmd/qamem
