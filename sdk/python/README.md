# SONA DB Official Python SDK

## Installation

```bash
pip install sona-db
```

## Quick Start

```python
from sonadb import SonaClient

client = SonaClient(
    base_url="http://127.0.0.1:7070",
    database="app",
    api_key="sona_live_...",
    timeout=10.0,
)

result = client.query("SELECT id, name FROM users WHERE id = 1;")
print(result.rows)
```

## Run Tests

```bash
python -m unittest discover -s tests -v
```
