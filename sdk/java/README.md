# QuickDB Official Java SDK

Zero-dependency Java 17 SDK compatible with Maven (`pom.xml`) and Gradle (`build.gradle`).

## Quick Start

```java
QuickClient client = new QuickClient(
    "http://127.0.0.1:7070",
    "app",
    "quickdb_live_...",
    "",
    Duration.ofSeconds(10),
    null
);

Map<String, Object> res = client.query("SELECT id, name FROM users WHERE id = 1;");
```

## Compile & Run Tests (Offline JDK 17)

```bash
javac -d out src/main/java/dev/quickdb/*.java src/test/java/dev/quickdb/*.java
java -cp out dev.quickdb.QuickClientTest
```
