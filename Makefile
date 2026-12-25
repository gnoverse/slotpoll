.DEFAULT_GOAL := help
.PHONY: help run test test-browser test-live install-browsers image

help: ## List the targets
	@awk -F ':.*## ' '/^[a-z-]+:.*## / { printf "%-18s %s\n", $$1, $$2 }' $(MAKEFILE_LIST)

run: ## Serve on http://127.0.0.1:8080, with /admin open to you
	go run . --local-admin admin@localhost --base-url http://127.0.0.1:8080

test: ## Run the tests that need neither a browser nor the network
	go vet ./...
	go test -race ./...

test-browser: ## Run the tests in Chromium (first time: make install-browsers)
	go vet -tags browser ./...
	go test -tags browser -run Browser -count=1 ./internal/web/

test-live: ## Read the real valsets from gnockpit
	go vet -tags live ./...
	go test -tags live -run Live -count=1 ./internal/valset/

install-browsers: ## Install the Chromium the browser tests use
	go run github.com/mxschmitt/playwright-go/cmd/playwright install chromium

image: ## Build the container image for the server
	docker build --platform linux/amd64 -t slotpoll:dev .
