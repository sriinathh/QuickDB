from quickdb import QuickClient


def main() -> None:
    client = QuickClient(base_url="http://127.0.0.1:7070", timeout=10.0)
    print("Health:", client.health())

    try:
        client.create_database("example_py")
    except Exception:
        pass

    client.use_database("example_py")
    client.query("CREATE TABLE IF NOT EXISTS users (id INT PRIMARY KEY, name TEXT NOT NULL);")
    try:
        client.query("INSERT INTO users (id, name) VALUES (1, 'Ada Lovelace');")
    except Exception:
        pass

    res = client.query("SELECT id, name FROM users WHERE id = 1;")
    print("Columns:", res.columns, "Rows:", res.rows, "Plan:", res.plan)


if __name__ == "__main__":
    main()
