export GOTOOLCHAIN = auto
PHONE ?= f9900
OUT = dist

.PHONY: test build demo pack deploy
test:
	test -z "$$(gofmt -l .)"
	go vet ./...
	GOOS=linux GOARCH=arm64 go vet ./...
	go test -race ./...
	node --check web/app.js

build:
	CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -ldflags "-s -w" -o $(OUT)/celldock-f9900 ./cmd/celldock-f9900

# The page on this computer, with a made-up phone. /demo/ring?n=5550119 calls it.
demo:
	go run ./cmd/celldock-f9900 -demo -dir $(OUT)/demo -run $(OUT)/demo-run -addr 127.0.0.1:7893

pack: build
	cp shell/* $(OUT)/
	tar -C $(OUT) -czf $(OUT)/celldock-f9900.tar.gz celldock-f9900 window.py install.sh celldock-f9900.service celldock-f9900.desktop

# Asks for the phone's sudo password.
deploy: pack
	scp $(OUT)/celldock-f9900.tar.gz $(PHONE):/tmp/
	ssh -t $(PHONE) 'd=$$(mktemp -d) && tar -C $$d -xzf /tmp/celldock-f9900.tar.gz && sudo sh $$d/install.sh; rm -rf $$d /tmp/celldock-f9900.tar.gz'
