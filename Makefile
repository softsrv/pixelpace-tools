# Checks for this repository. Running the stacks needs no make (see README.md):
#
#   docker compose -f compose.development.yaml up --build
#   docker compose -f compose.production.yaml up -d

.PHONY: config test

# docker compose's own validation of both files. The production file needs a
# .env.production beside it, so it's checked in a scratch directory with the
# example standing in.
config:
	docker compose -f compose.development.yaml config -q
	@tmp=$$(mktemp -d) && trap 'rm -rf "$$tmp"' EXIT && \
	  cp compose.production.yaml "$$tmp/" && \
	  cp .env.production.example "$$tmp/.env.production" && \
	  docker compose -f "$$tmp/compose.production.yaml" config -q && \
	  echo "compose files OK"

# The guards in compose_test.go.
test: config
	go test ./...
