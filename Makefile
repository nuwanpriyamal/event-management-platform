.PHONY: up seed test down logs agent agent-demo lint web-dev

# Start Postgres 18, Kratos, the API and the web client (http://localhost:3000); returns once all are healthy.
up:
	docker compose up -d --build --wait

# 50 events, 5k users, 50k invitations, DST/time-zone edge cases, demo logins.
seed:
	docker compose run --rm seed

# Go: unit + integration + contract + agent tests against the running stack.
# Web: generated types match the spec, typecheck, unit tests.
test:
	docker compose build test web-test
	docker compose run --rm test
	docker compose run --rm web-test

# Interactive read-only agent (set LLM_API_KEY and LLM_MODEL), or scripted demo without a key.
agent:
	docker compose run --rm agent

agent-demo:
	docker compose run --rm agent --demo

logs:
	docker compose logs -f api web

# Web client with hot reload on http://localhost:5173 (needs Node 22; the stack must be up).
web-dev:
	cd web && npm install && npm run dev

down:
	docker compose --profile tools down -v
