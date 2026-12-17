BINARY := topodiff

.PHONY: build test vet demo clean

build:
	go build -o $(BINARY) ./cmd/topodiff

test:
	go test -race -cover ./...

vet:
	go vet ./...

demo: build
	./$(BINARY) diff examples/base examples/head --format html -o demo-diff.html
	./$(BINARY) diff examples/base examples/head

clean:
	rm -f $(BINARY) demo-diff.html pr-diff.md
