.PHONY: migrate run generate lint test test-integration

LOAD_ENV = set -a; [ ! -f .env ] || . ./.env; set +a;

migrate:
	$(LOAD_ENV) go tool goose -dir ./migrations postgres "$$DATABASE_URL" up

run:
	$(LOAD_ENV) go run ./cmd/trip-service

generate:
	go tool oapi-codegen -generate types,chi-server -package generated \
		-include-operation-ids createTrip,getTrip,finishTrip,createTripPosition,listTripPositions,health,ready \
		-o internal/generated/api.gen.go contracts/openapi/trip-service.openapi.yaml
	go generate ./...
	 set -eu; \
     plugins=$$(mktemp -d); \
     trap 'rm -rf "$$plugins"' EXIT; \
     go build -o "$$plugins/" \
         google.golang.org/protobuf/cmd/protoc-gen-go \
         google.golang.org/grpc/cmd/protoc-gen-go-grpc; \
     PATH="$$plugins:$$PATH" protoc -I contracts/proto \
         --go_out=internal/generated --go_opt=paths=source_relative \
         --go-grpc_out=internal/generated --go-grpc_opt=paths=source_relative \
         contracts/proto/trip/v1/trip_service.proto

lint:
	go tool golangci-lint run ./...

test:
	go test -race -count=2 -cover ./...

test-integration:
	$(LOAD_ENV) go test -race -count=1 -tags integration ./...
