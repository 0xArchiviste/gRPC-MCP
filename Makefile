PYTHON ?= python3

.PHONY: proto-go proto-python proto all test-go test-python

proto-go:
	PATH="$$(go env GOPATH)/bin:$$PATH" protoc -I proto \
		--go_out=internal/gen --go_opt=paths=source_relative \
		--go-grpc_out=internal/gen --go-grpc_opt=paths=source_relative \
		proto/mcp/v1/mcp.proto

proto-python:
	$(PYTHON) -m grpc_tools.protoc -I proto \
		--python_out=python/mcp_grpc/_gen \
		--grpc_python_out=python/mcp_grpc/_gen \
		proto/mcp/v1/mcp.proto

proto: proto-go proto-python

test-go:
	go test ./...

test-python:
	cd python && $(PYTHON) -m pytest -q

all: proto test-go test-python
