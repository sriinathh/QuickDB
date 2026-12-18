# QuickDB Official Python SDK

## Installation

```bash
pip install quickdb
```

## Quick Start

```python
from quickdb import QuickClient

client = QuickClient(
    base_url="http://127.0.0.1:7070",
    database="app",
    api_key="quickdb_live_...",
    timeout=10.0,
)

result = client.query("SELECT id, name FROM users WHERE id = 1;")
print(result.rows)
```

## Run Tests

```bash
python -m unittest discover -s tests -v
```
