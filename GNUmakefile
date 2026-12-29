-include .env
export

PARALLEL ?= 2

default: fmt lint install generate

build:
	go build -v ./...

install: build
	go install -v ./...

lint:
	golangci-lint cache clean
	golangci-lint run

generate:
	cd tools; go generate ./...

fmt:
	gofmt -s -w -e .

test:
	go test -v -cover -timeout=120s -parallel=10 ./...

# Set PARALLEL to control maximum parallel tests (default: 2)
# Example: make testacc PARALLEL=4
# Use TESTARGS to pass additional `go test` flags, for example:
#   make testacc TESTARGS='-run=TestAccImagesDataSource' PARALLEL=1
# Note: Make expands single `$` in recipes; double trailing `$` as `$$`, e.g.:
#   make testacc TESTARGS='-run=^TestAccKeypairResource_basic$$'
TESTARGS ?=

testacc-precheck:
	ZILLAFORGE_PRECHECK_GATE=1 TF_ACC=1 go test -run='^TestAccFullSuitePreCheck$$' -count=1 -v ./internal/provider/

testacc:
	@echo "Running acceptance tests with -parallel=$(PARALLEL)"; \
	if scripts/test_has_run.sh $(TESTARGS); then \
		TF_ACC=1 go test -coverprofile=coverage.out --count 1 -v -cover -timeout 120m -failfast -parallel $(PARALLEL) ./... $(TESTARGS); \
	else \
		rc=$$?; \
		if [ $$rc -eq 2 ]; then \
			echo "error: -run flag requires a non-empty argument" >&2; \
			exit 2; \
		fi; \
		$(MAKE) testacc-precheck && TF_ACC=1 go test -coverprofile=coverage.out --count 1 -v -cover -timeout 120m -failfast -parallel $(PARALLEL) ./... $(TESTARGS); \
	fi

coverage: testacc
	@go tool cover -html=coverage.out -o coverage.html
	@echo "Coverage report generated: coverage.html"

PROVIDER_VERSION ?= $(shell test -f VERSION && cat VERSION || echo 0.0.0)
image:
	docker build --build-arg PROVIDER_VERSION=${PROVIDER_VERSION} -t Zillaforge/terraform:${PROVIDER_VERSION} .

verification_plan:
	terraform -chdir=./examples/verification plan

verification_apply:
	terraform -chdir=./examples/verification apply -auto-approve

verification_destroy:
	terraform -chdir=./examples/verification destroy -auto-approve

.PHONY: fmt lint test testacc testacc-precheck build install generate verification_plan verification_apply verification_destroy
