GO        ?= go
PYTHON    ?= python3
PKG       := ./...
BIN       := bin
IMAGE     ?= zoikotax/ztax-core
TRAIN_APP ?= 0.0.0-dev

.DEFAULT_GOAL := help

.PHONY: help
help: ## Show this help
	@grep -hE '^[a-zA-Z_-]+:.*?## ' $(MAKEFILE_LIST) | awk 'BEGIN{FS=":.*?## "};{printf "  \033[36m%-16s\033[0m %s\n", $$1, $$2}'

.PHONY: tidy
tidy: ## Resolve and pin the module graph
	$(GO) mod tidy

.PHONY: build
build: ## Build all commands
	$(GO) build -o $(BIN)/ ./cmd/...

.PHONY: run
run: ## Run ztax-core with a local development environment
	env $$(cat .env.local | xargs) $(GO) run ./cmd/ztax-core

.PHONY: test
test: ## Tier 1 — unit and property tests (ADR-0018)
	$(GO) test -race -count=1 $(PKG)

.PHONY: test-eval
test-eval: ## Engine-based checks of the explanation claim checks (build tag eval). Needs only files in this repository
	$(GO) test -race -count=1 -tags eval ./internal/app/...

.PHONY: test-integration
test-integration: ## Tier 3 — against a real PostgreSQL/PostGIS. Needs ZTAX_TEST_DATABASE_URL
	@test -n "$$ZTAX_TEST_DATABASE_URL" || 		(echo "ZTAX_TEST_DATABASE_URL is not set; run 'make up' and see backend/README.md" && exit 1)
	$(GO) test -race -count=1 -tags=integration $(PKG)

.PHONY: migrate
migrate: ## Apply the cell schema. Needs ZTAX_MIGRATE_DATABASE_URL and ZTAX_ENVIRONMENT
	$(GO) run ./cmd/ztax-migrate up

.PHONY: migrate-status
migrate-status: ## Report the applied schema version without changing anything
	$(GO) run ./cmd/ztax-migrate status

.PHONY: golden
golden: ## Tier 2 — golden vectors, exact assertions, hermetic
	$(GO) test -count=1 -run 'TestGolden' $(PKG)

.PHONY: golden-crosscheck
golden-crosscheck: ## ADR-0002 c2 — the same vectors under Python decimal, no Go involved
	$(PYTHON) tools/decimalcrosscheck/crosscheck.py testdata/golden/decimal

.PHONY: golden-register
golden-register: ## Re-baseline vector digests. A reviewed act, not a test fix (ADR-0002 §6)
	$(PYTHON) tools/decimalcrosscheck/register.py testdata/golden/decimal

.PHONY: golden-register-w2
golden-register-w2: ## Re-baseline the determination and classification corpora. Reviewed, like golden-register
	$(PYTHON) tools/decimalcrosscheck/register.py testdata/golden/determination
	$(PYTHON) tools/decimalcrosscheck/register.py testdata/golden/classification

# --- content (CONTENT train) ------------------------------------------------
#
# The development signing key is generated on demand into content/.keys, which
# is gitignored. A production pack is signed by the KMS and the private key
# never leaves it (ADR-0017 2.6), so this target is not the path that does it.

#
# CONTENT_PACK_NAME picks the pack a cell runs, one per cell (the loader
# refuses a directory holding two). Each pack builds into its own directory
# under content/build, so switching packs never leaves a second bundle where a
# cell would find it:
#
#   global-telecom    location-aware taxes by country and province (RESEARCH)
#   training-telecom  the playbook's training fixtures (fictional territories)
#   eu-vat            the rule-graph worked pack the Postman run is written for

CONTENT_DIR       ?= ../content
CONTENT_PACK_NAME ?= global-telecom
CONTENT_PACKS     := global-telecom training-telecom eu-vat
CONTENT_PACK      ?= $(CONTENT_DIR)/packs/$(CONTENT_PACK_NAME)/$(CONTENT_PACK_NAME).ztax
CONTENT_BUILD     ?= $(CONTENT_DIR)/build/$(CONTENT_PACK_NAME)
CONTENT_KEYS      ?= $(CONTENT_DIR)/.keys
CONTENT_KEY_ID    ?= content-dev-2026
# The bundle identity is the source's own `bundle` line, so it cannot drift
# from the pack it names.
CONTENT_BUNDLE      ?= $(shell sed -n 's/^bundle "\(.*\)"/\1/p' $(CONTENT_PACK))
CONTENT_AUTHOR_ID   ?= content-author-dev-2026
CONTENT_APPROVER_ID ?= content-approver-dev-2026
CONTENT_AUTHOR      ?= analyst:dev-author
CONTENT_APPROVER    ?= counsel:dev-approver
CONTENT_VERSION ?= 0.0.0-dev
KEY_FROM        ?= 2026-01-01T00:00:00Z
KEY_UNTIL       ?= 2030-01-01T00:00:00Z
CONTENTC        := ZTAX_ENVIRONMENT=development $(GO) run ./cmd/ztax-contentc
KEY_WINDOW      := -not-before $(KEY_FROM) -not-after $(KEY_UNTIL)
CONTENT_MANIFEST := $(CONTENT_BUILD)/$(CONTENT_BUNDLE).manifest.json

.PHONY: content-keys
content-keys: ## Generate development release, author and approver keys and their keyring
	@mkdir -p $(CONTENT_KEYS)
	@test -f $(CONTENT_KEYS)/signing.pem  || $(CONTENTC) keygen -key $(CONTENT_KEYS)/signing.pem  -keyring $(CONTENT_KEYS)/keyring.json -key-id $(CONTENT_KEY_ID) $(KEY_WINDOW)
	@test -f $(CONTENT_KEYS)/author.pem   || $(CONTENTC) keygen -key $(CONTENT_KEYS)/author.pem   -keyring $(CONTENT_KEYS)/keyring.json -key-id $(CONTENT_AUTHOR_ID) $(KEY_WINDOW)
	@test -f $(CONTENT_KEYS)/approver.pem || $(CONTENTC) keygen -key $(CONTENT_KEYS)/approver.pem -keyring $(CONTENT_KEYS)/keyring.json -key-id $(CONTENT_APPROVER_ID) $(KEY_WINDOW)

# The evidence-seal hierarchy is its own (ADR-0017 §2.6): a key that can sign
# a content bundle must not be able to sign a period seal, so the development
# seal key lives apart from the content keys. Like them it is gitignored, and
# kms refuses it outside development.
SEAL_KEYS   ?= ../.seal-keys
SEAL_KEY_ID ?= evidence-seal-dev-2026

.PHONY: seal-keys
seal-keys: ## Generate the development evidence-seal key and its keyring (ZTAX_SEAL_*)
	@mkdir -p $(SEAL_KEYS)
	@test -f $(SEAL_KEYS)/signing.pem || $(CONTENTC) keygen -key $(SEAL_KEYS)/signing.pem -keyring $(SEAL_KEYS)/keyring.json -key-id $(SEAL_KEY_ID) $(KEY_WINDOW)

.PHONY: content
content: content-keys ## Compile (pack + rights gates), approve four-eyes, seal (ADR-0005 2.1)
	$(CONTENTC) compile -source $(CONTENT_PACK) -out $(CONTENT_BUILD)
	$(CONTENTC) approve -bundle $(CONTENT_MANIFEST) -role AUTHOR   -principal $(CONTENT_AUTHOR)   -key $(CONTENT_KEYS)/author.pem   -key-id $(CONTENT_AUTHOR_ID) $(KEY_WINDOW)
	$(CONTENTC) approve -bundle $(CONTENT_MANIFEST) -role APPROVER -principal $(CONTENT_APPROVER) -key $(CONTENT_KEYS)/approver.pem -key-id $(CONTENT_APPROVER_ID) $(KEY_WINDOW)
	$(CONTENTC) sign -bundle $(CONTENT_MANIFEST) -key $(CONTENT_KEYS)/signing.pem -key-id $(CONTENT_KEY_ID) $(KEY_WINDOW) -content-version $(CONTENT_VERSION)

.PHONY: content-verify
content-verify: ## Verify the sealed bundle the way a production cell loads it (four-eyes included)
	$(CONTENTC) verify -dir $(CONTENT_BUILD) -keyring $(CONTENT_KEYS)/keyring.json -environment production

.PHONY: content-all
content-all: ## Compile, approve and seal every pack, each into content/build/<pack>
	@for p in $(CONTENT_PACKS); do $(MAKE) --no-print-directory content CONTENT_PACK_NAME=$$p || exit 1; done

.PHONY: content-verify-all
content-verify-all: ## Verify every sealed pack the way a production cell loads it
	@for p in $(CONTENT_PACKS); do $(MAKE) --no-print-directory content-verify CONTENT_PACK_NAME=$$p || exit 1; done

# --- contracts (SCHEMA train) -----------------------------------------------

CONTRACTS_DIR ?= ../contracts
SDK_TS_DIR    ?= ../sdk/typescript

.PHONY: contract
contract: ## Lint the contract and regenerate everything derived from it
	cd $(CONTRACTS_DIR) && npm run lint && npm run export && npm run routes && npm run postman

.PHONY: contract-check
contract-check: ## ADR-0010 c3 and c4 — the contract's rules, and that the export was generated
	cd $(CONTRACTS_DIR) && npm run check

.PHONY: api-gen
api-gen: ## ADR-0010 §2.1 — regenerate the wire types from the contract's 3.1 export
	$(GO) generate ./internal/transport/http/gen

.PHONY: api-gen-check
api-gen-check: api-gen ## ADR-0010 c1 — fail if the committed wire types are not what the contract generates
	git diff --exit-code -- internal/transport/http/gen/ || 		(echo "internal/transport/http/gen is stale or hand-edited — run 'make api-gen' and commit" && exit 1)

.PHONY: sdk
sdk: ## Regenerate the TypeScript SDK's types from the contract and test it
	cd $(SDK_TS_DIR) && npm run generate && npm run build && node --test test/*.test.js

.PHONY: lint
lint: ## Architectural controls as lint (ADR-0007 §2.5, ADR-0006 §2.6)
	golangci-lint run

.PHONY: vet
vet: ## Standard go vet
	$(GO) vet $(PKG)

.PHONY: fmt
fmt: ## Format everything this repository owns. vendor/ is upstream's and is left alone
	@gofmt -w $$(find . -name '*.go' -not -path './vendor/*')

.PHONY: fmt-check
fmt-check: ## Fail if anything this repository owns is not gofmt-clean
	@out=$$(gofmt -l . | grep -v "^vendor/"); if [ -n "$$out" ]; then echo "not gofmt-clean:"; echo "$$out"; exit 1; fi

.PHONY: fiscalfloat
fiscalfloat: ## ADR-0001 control 1 — float64 unreachable from Money/Rate/Quantity
	cd tools/fiscalfloat && $(GO) build -o ../../$(BIN)/fiscalfloat ./cmd/fiscalfloat
	./$(BIN)/fiscalfloat ./...

.PHONY: fiscalfloat-test
fiscalfloat-test: ## Prove the analyzer works before trusting it as a gate
	cd tools/fiscalfloat && $(GO) test ./...

.PHONY: vendor
vendor: ## ADR-0001 control 6 — vendor apd so the source survives upstream
	$(GO) mod vendor

.PHONY: vendor-verify
vendor-verify: ## Fail if vendor/ has drifted or been patched in place
	$(GO) mod vendor
	git diff --exit-code -- vendor/ || \
		(echo "vendor/ is out of date or locally patched — see ADR-0001 §9.2" && exit 1)

.PHONY: cover
cover: ## Coverage report. Reported, never gated (ADR-0018 §2.9)
	$(GO) test -coverprofile=coverage.out $(PKG)
	$(GO) tool cover -func=coverage.out | tail -1

.PHONY: docker-build
docker-build: ## Build the ztax-core image
	docker build --target ztax-core -t $(IMAGE):$(TRAIN_APP) .

.PHONY: docker-release
docker-release: ## Build with SBOM and provenance attached (W1 lane B)
	docker buildx build --target ztax-core \
		--sbom=true --provenance=mode=max \
		-t $(IMAGE):$(TRAIN_APP) .
	@echo "NOTE: buildx emits SPDX. Build Plan §7 requires CycloneDX —"
	@echo "      conversion and signing are lane B work, not done here."

.PHONY: up
up: ## Start the local cell — postgres + ztax-core + ztax-web (settings in ../.env)
	@test -f ../.env || { cp ../.env.example ../.env && echo "created ../.env from ../.env.example"; }
	docker compose -f ../docker-compose.yml up --build -d
	@echo "ztax-core on http://localhost:$${CORE_PORT:-8080}/healthz, ztax-web on http://localhost:$${WEB_PORT:-3000} (ports as set in ../.env)"

.PHONY: down
down: ## Stop the local cell, keeping the database volume
	docker compose -f ../docker-compose.yml down

.PHONY: down-clean
down-clean: ## Stop the local cell and destroy the database volume
	docker compose -f ../docker-compose.yml down -v

.PHONY: logs
logs: ## Follow ztax-core logs
	docker compose -f ../docker-compose.yml logs -f ztax-core

.PHONY: check
check: fmt-check vet fiscalfloat lint test golden-crosscheck vendor-verify content-all content-verify-all contract-check api-gen-check ## Everything that gates a commit

.PHONY: clean
clean: ## Remove build output
	rm -rf $(BIN) coverage.out
