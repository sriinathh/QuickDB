.PHONY: build test test-all bench run-server clean

build:
	go build -o bin/quickdb-server ./cmd/quickdb-server
	go build -o bin/quickdb-cli ./cmd/quickdb-cli

test:
	go vet ./...
	go test -count=1 ./sdk/golang ./tests/unit ./tests/recovery ./tests/integration

test-all: test
	node --test sdk/nodejs/tests/client.test.ts
	python -m unittest discover -s sdk/python/tests -v
	mkdir -p bin/java-check && javac -d bin/java-check sdk/java/src/main/java/dev/quickdb/*.java sdk/java/src/test/java/dev/quickdb/*.java && java -cp bin/java-check dev.quickdb.QuickClientTest
	dotnet run --project sdk/csharp/tests/QuickClientTests.csproj
	php -d zend.assertions=1 -d assert.exception=1 sdk/php/tests/QuickClientTest.php
	npm --prefix dashboard run typecheck
	npm --prefix dashboard run build

bench:
	go test -bench=. -benchmem ./tests/benchmarks/...

run-server:
	go run ./cmd/quickdb-server -data-dir ./data -port 7070

clean:
	rm -rf bin data
