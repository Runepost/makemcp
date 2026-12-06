# Example Makefile for makemcp. Only targets with an `## mcp:` tag are exposed.
# Run:  makemcp check examples && makemcp approve examples && makemcp examples --bind 127.0.0.1

.PHONY: test greet build rollback deploy

## mcp: Run tests, optionally filtered
## mcp-arg: FILTER string /[A-Za-z0-9_][A-Za-z0-9_:.\/-]{0,99}/ optional -- Test name filter
## mcp-arg: SUITE enum unit,integration default=unit -- Which test suite to run
## mcp-timeout: 600
test:
	@echo "suite=$$SUITE filter=$${FILTER:-<none>}"

## mcp: Print a greeting
## mcp-arg: NAME string /[A-Za-z][A-Za-z ]{0,29}/ -- Who to greet
## mcp-arg: LOUD bool optional -- Shout the greeting
greet:
	@if [ -n "$$LOUD" ]; then echo "HELLO, $$NAME!"; else echo "Hello, $$NAME."; fi

## mcp: Build into a directory inside the project
## mcp-arg: OUT path default=dist -- Output directory
## mcp-readonly: false
build:
	@mkdir -p "$$OUT" && echo "built into $$OUT"

## mcp: Roll back migrations
## mcp-arg: STEPS int 1..5 default=1 -- Number of migrations to roll back
## mcp-danger: true
rollback:
	@echo "rolling back $$STEPS step(s)"

# Not tagged, so invisible to the agent.
deploy:
	@echo "deploying to production"
