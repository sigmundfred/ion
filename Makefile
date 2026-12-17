VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -s -w -X main.version=$(VERSION)
BINS    := ion ion-sim ion-bbox ion-sonos ion-tuya ion-firetv ion-deco ion-esphome ion-meteo ion-zwave ion-camera ion-agent ion-wireguard
# os/arch[/arm version]: MXQ Pro 4K (Armbian) et RPi 3/4/5 64 bits, RPi 2/3 32 bits,
# RPi 1/Zero, PC Linux, Mac Apple Silicon et Intel.
TARGETS := linux/arm64 linux/arm/7 linux/arm/6 linux/amd64 darwin/arm64 darwin/amd64

.PHONY: build test run sim dist linux-arm64 clean

build:
	go build -ldflags '$(LDFLAGS)' -o bin/ ./cmd/...

test:
	go test -race ./...

run: build
	./bin/ion -debug

sim: build
	./bin/ion-sim -motion-every 20s -button-every 45s

dist:
	@for t in $(TARGETS); do \
		os=$$(echo $$t | cut -d/ -f1); arch=$$(echo $$t | cut -d/ -f2); arm=$$(echo $$t | cut -d/ -f3); \
		suffix=$$os-$$arch$${arm:+v$$arm}; \
		for b in $(BINS); do \
			echo "dist/$$b-$$suffix"; \
			CGO_ENABLED=0 GOOS=$$os GOARCH=$$arch GOARM=$$arm go build -trimpath -ldflags '$(LDFLAGS)' -o dist/$$b-$$suffix ./cmd/$$b || exit 1; \
		done; \
	done

# Tous les binaires pour Linux 64 bits ARM seulement (MXQ Pro 4K, RPi 3/4/5) :
# dist/<nom>-linux-arm64
linux-arm64:
	@$(MAKE) --no-print-directory dist TARGETS=linux/arm64

clean:
	go clean
	$(RM) -r bin dist
