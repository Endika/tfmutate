# Development tasks for tfmutate. Requires go and golangci-lint; `mutation`
# also needs gremlins (https://github.com/go-gremlins/gremlins).
.DEFAULT_GOAL := build
.PHONY: build lint test mutation

build: ## Build bin/tfmutate
	go build -o bin/tfmutate ./cmd/tfmutate

lint: ## gofmt, go vet and golangci-lint
	test -z "$$(gofmt -l .)"
	go vet ./...
	golangci-lint run

test: ## Run the tests with the race detector
	go test -race ./...

mutation: ## Mutation-test the Go code with gremlins and the extra mutators
	gremlins unleash \
	  --invert-assignments --invert-bitwise --invert-bwassign \
	  --invert-logical --invert-loopctrl --remove-self-assignments
