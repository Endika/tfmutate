# Development tasks for tfmutate. Requires go and golangci-lint; `mutation`
# also needs gremlins (https://github.com/go-gremlins/gremlins).
.DEFAULT_GOAL := build
.PHONY: build lint test mutation mutation-summary

build: ## Build bin/tfmutate
	go build -o bin/tfmutate ./cmd/tfmutate

lint: ## gofmt, go vet and golangci-lint
	test -z "$$(gofmt -l .)"
	go vet ./...
	golangci-lint run

test: ## Run the tests with the race detector
	go test -race ./...

# BASE limits the run to the lines changed since that ref; empty mutates everything.
BASE ?=

# gremlins' efficacy thresholds fail when every mutant is skipped, as on a diff with no Go
# code, so the gate reads the counts instead. No report is written when there are no mutants.
mutation: ## Mutation-test with gremlins; fails on any surviving or uncovered mutant
	rm -f mutation.json
	gremlins unleash $(if $(BASE),--diff $(BASE)) --output mutation.json \
	  --invert-assignments --invert-bitwise --invert-bwassign \
	  --invert-logical --invert-loopctrl --remove-self-assignments
	test ! -f mutation.json || $(MAKE) --no-print-directory mutation-summary
	test ! -f mutation.json || jq -e '.mutants_lived == 0 and .mutants_not_covered == 0' mutation.json

# Gremlins logs every mutant, so the survivors are listed again at the end; on
# GitHub Actions they are also annotations on the lines of the diff.
SURVIVORS = [.files[] | .file_name as $$f | .mutations[] \
  | select(.status == "LIVED" or .status == "NOT COVERED") | .file = $$f] \
  | sort_by(.file, .line, .column)

mutation-summary: ## List the surviving and uncovered mutants of mutation.json
	@jq -r '$(SURVIVORS) | "\nMutants to fix: \(length)", (.[] | "  \(.status)\t\(.file):\(.line):\(.column)\t\(.type)")' mutation.json
	@if [ -n "$$GITHUB_ACTIONS" ]; then jq -r '$(SURVIVORS) | .[] | "::error file=\(.file),line=\(.line),col=\(.column),title=Mutant \(.status)::\(.type)"' mutation.json; fi
