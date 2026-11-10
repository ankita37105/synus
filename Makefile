# Nexus dev tooling. POSIX sh recipes; see scripts/.
.PHONY: dev build test vet seed backup docker key

IMAGE ?= nexus:latest
# go-sqlite3 needs sqlite_fts5 for the vault schema; every Go build/test uses it.
GOTAGS ?= sqlite_fts5

dev:
	sh scripts/dev.sh

build:
	cd web-panel && npm ci && npm run build
	cd engine-go && CGO_ENABLED=1 go build -tags $(GOTAGS) -trimpath -ldflags="-s -w" -o ../bin/nx-hub ./cmd/nx-hub

test:
	cd engine-go && CGO_ENABLED=1 go test -tags $(GOTAGS) -race -count=1 ./...

vet:
	cd engine-go && CGO_ENABLED=1 go vet -tags $(GOTAGS) ./...

seed:
	sh scripts/seed.sh

backup:
	sh scripts/backup.sh

key:
	@sh scripts/genkey.sh

docker:
	docker build -t $(IMAGE) .
