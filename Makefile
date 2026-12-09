SRC := ./cmd/mu
OUT := ./bin/mu

build:
	go build -o ${OUT} ${SRC}

run: build
	${OUT}

fmt:
	goimports -w .

lint:
	golangci-lint fmt --diff
	golangci-lint run

test:
	go test -race ./...

check: lint test

clean:
	rm -f ${OUT}

re: clean build

.PHONY: build run fmt lint test check clean re
