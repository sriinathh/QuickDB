.PHONY: build test test-all bench run-server clean

build:
	go build -o bin/sona-server ./cmd/sona-server
	go build -o bin/sona-cli ./cmd/sona-cli

test:
	go vet ./...
	go test -count=1 ./sdk/golang ./tests/unit ./tests/recovery ./tests/integration

test-all: test
	node --test sdk/nodejs/tests/client.test.ts
	python -m unittest discover -s sdk/python/tests -v
	mkdir -p bin/java-check && javac -d bin/java-check sdk/java/src/main/java/dev/sonadb/*.java sdk/java/src/test/java/dev/sonadb/*.java && java -cp bin/java-check dev.sonadb.SonaClientTest
	dotnet run --project sdk/csharp/tests/SonaClientTests.csproj
	php -d zend.assertions=1 -d assert.exception=1 sdk/php/tests/SonaClientTest.php
	npm --prefix dashboard run typecheck
	npm --prefix dashboard run build

bench:
	go test -bench=. -benchmem ./tests/benchmarks/...

run-server:
	go run ./cmd/sona-server -data-dir ./data -port 7070

clean:
	rm -rf bin data
