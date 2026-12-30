.PHONY: up seed test down logs agent agent-demo lint

# Start Postgres 18, Kratos and the API; returns once all are healthy.
up:
	docker compose up -d --build --wait

# 50 events, 5k users, 50k invitations, DST/time-zone edge cases, demo logins.
seed:
	docker compose run --rm seed

# Unit + integration + contract + race tests, in a container against the running stack.
test:
	docker compose build test
	docker compose run --rm test

# Interactive read-only agent (set LLM_API_KEY and LLM_MODEL), or scripted demo without a key.
agent:
	docker compose run --rm agent

agent-demo:
	docker compose run --rm agent --demo

logs:
	docker compose logs -f api

down:
	docker compose --profile tools down -v
