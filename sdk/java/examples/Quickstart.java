import dev.quickdb.QuickClient;
import java.time.Duration;
import java.util.Map;

public class Quickstart {
    public static void main(String[] args) {
        QuickClient client = new QuickClient(
                "http://127.0.0.1:7070",
                "",
                "",
                "",
                Duration.ofSeconds(10),
                null
        );

        System.out.println("Health: " + client.health());
        try {
            client.createDatabase("example_java");
        } catch (Exception ignored) {}

        client.useDatabase("example_java");
        client.query("CREATE TABLE IF NOT EXISTS users (id INT PRIMARY KEY, name TEXT NOT NULL);");
        try {
            client.query("INSERT INTO users (id, name) VALUES (1, 'Ada Lovelace');");
        } catch (Exception ignored) {}

        Map<String, Object> res = client.query("SELECT id, name FROM users WHERE id = 1;");
        System.out.println("Query result: " + res);
    }
}
