# SONA DB Official Java SDK

Zero-dependency Java 17 SDK compatible with Maven (`pom.xml`) and Gradle (`build.gradle`).

## Quick Start

```java
SonaClient client = new SonaClient(
    "http://127.0.0.1:7070",
    "app",
    "sona_live_...",
    "",
    Duration.ofSeconds(10),
    null
);

Map<String, Object> res = client.query("SELECT id, name FROM users WHERE id = 1;");
```

## Compile & Run Tests (Offline JDK 17)

```bash
javac -d out src/main/java/dev/sonadb/*.java src/test/java/dev/sonadb/*.java
java -cp out dev.sonadb.SonaClientTest
```
