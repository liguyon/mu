SRC := ./cmd/mu
OUT := ./bin/mu

.PHONY: build run fmt check clean

build:
	go build -o ${OUT} ${SRC}

run: build
	${OUT}

fmt:
	goimports -w .

check:
	@if command -v gocheck >/dev/null 2>&1; then \
		gocheck; \
	else \
		go mod tidy && \
		golangci-lint fmt && \
		golangci-lint run --fix=false && \
		go test ./...; \
	fi

ci:
	@if command -v gocheck >/dev/null 2>&1; then \
		gocheck -mode=ci; \
	else \
		go mod tidy -diff && \
		golangci-lint fmt --diff && \
		golangci-lint run --fix=false && \
		go test -race -shuffle=on ./...; \
	fi

clean:
	rm -f ${OUT}
