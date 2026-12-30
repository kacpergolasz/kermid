VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo 0.1.0)
LDFLAGS := -s -w -X main.version=$(VERSION)
GOBUILD := CGO_ENABLED=0 go build -trimpath -ldflags "$(LDFLAGS)"
PREFIX  ?= /usr
DESTDIR ?=

# GOOS/GOARCH[/GOARM|GOMIPS] targets for `make cross`
TARGETS := linux/amd64 linux/arm64 linux/arm/7 linux/arm/6 linux/mipsle/softfloat linux/mips/softfloat linux/386

.PHONY: all build test vet cross install uninstall docker check clean

all: test build

build:
	$(GOBUILD) -o bin/kermid ./cmd/kermid

test:
	go test ./...

vet:
	go vet ./...

check: build
	./bin/kermid check --configpath configs

cross:
	@mkdir -p dist
	@for t in $(TARGETS); do \
		os=$$(echo $$t | cut -d/ -f1); arch=$$(echo $$t | cut -d/ -f2); var=$$(echo $$t | cut -d/ -f3); \
		out=dist/kermid-$(VERSION)-$$os-$$arch$${var:+-$$var}; env=""; \
		case $$arch in arm) env="GOARM=$$var";; mips|mipsle) env="GOMIPS=$$var";; esac; \
		echo "build $$out"; \
		env GOOS=$$os GOARCH=$$arch $$env $(GOBUILD) -o $$out ./cmd/kermid || exit 1; \
	done

# install does not build: run `make build` as yourself first (root usually has no Go in PATH)
install:
	@test -x bin/kermid || { echo "bin/kermid missing: run 'make build' first (without sudo)"; exit 1; }
	install -Dm755 bin/kermid $(DESTDIR)$(PREFIX)/bin/kermid
	install -d $(DESTDIR)/etc/kermid
	cp -rn configs/. $(DESTDIR)/etc/kermid/
	install -Dm644 contrib/systemd/kermid.service $(DESTDIR)/etc/systemd/system/kermid.service
	install -Dm644 contrib/systemd/kermid@.service $(DESTDIR)/etc/systemd/system/kermid@.service
	[ -e $(DESTDIR)/etc/default/kermid ] || install -Dm644 contrib/default/kermid $(DESTDIR)/etc/default/kermid
	install -Dm644 contrib/udev/99-airios.rules $(DESTDIR)/etc/udev/rules.d/99-airios.rules

uninstall:
	rm -f $(DESTDIR)$(PREFIX)/bin/kermid $(DESTDIR)/etc/systemd/system/kermid.service \
	      $(DESTDIR)/etc/systemd/system/kermid@.service $(DESTDIR)/etc/udev/rules.d/99-airios.rules

docker:
	docker build --build-arg VERSION=$(VERSION) -t kermid:$(VERSION) -t kermid:latest .

clean:
	rm -rf bin dist
