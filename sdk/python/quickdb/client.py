"""Official Python client for QuickDB."""

from __future__ import annotations

from dataclasses import dataclass, field
import json
import socket
from typing import Any, Callable, Dict, List, Optional, Tuple
from urllib.error import HTTPError, URLError
from urllib.parse import quote
from urllib.request import Request, urlopen

from .errors import QuickError, QuickTimeoutError

TransportFn = Callable[[str, str, Dict[str, str], Optional[bytes], float], Tuple[int, bytes]]


@dataclass
class QueryResult:
    columns: List[str] = field(default_factory=list)
    rows: List[List[Any]] = field(default_factory=list)
    rows_affected: int = 0
    plan: str = ""
    message: str = ""
    duration_ms: float = 0.0


@dataclass
class Record:
    database: str
    table: str
    key: str
    value: Any
    lsn: int
    updated_at: str


@dataclass
class LoginResult:
    token: str
    token_type: str
    username: str
    role: str
    allowed_databases: List[str]


@dataclass
class PreparedStatement:
    id: str
    sql: str
    database: str = ""


class QuickTransaction:
    """Represents an active ACID transaction on QuickDB."""

    def __init__(
        self,
        client: "QuickClient",
        transaction_id: int,
        isolation_level: str,
        state: str,
    ) -> None:
        self._client = client
        self.transaction_id = transaction_id
        self.isolation_level = isolation_level
        self.state = state

    def query(self, sql: str, database: Optional[str] = None) -> QueryResult:
        db = self._client._require_database(database)
        data = self._client._request(
            "POST",
            f"/api/v1/transactions/{self.transaction_id}/query",
            {"database": db, "sql": sql},
        )
        return _to_query_result(data)

    def commit(self) -> None:
        data = self._client._request("POST", f"/api/v1/transactions/{self.transaction_id}/commit")
        self.state = data.get("state", "COMMITTED")

    def rollback(self) -> None:
        data = self._client._request("POST", f"/api/v1/transactions/{self.transaction_id}/rollback")
        self.state = data.get("state", "ABORTED")

    def __enter__(self) -> "QuickTransaction":
        return self

    def __exit__(self, exc_type: Any, exc: Any, tb: Any) -> None:
        if self.state == "ACTIVE":
            if exc_type is None:
                self.commit()
            else:
                self.rollback()


class QuickClient:
    """HTTP/JSON v1 client for QuickDB."""

    def __init__(
        self,
        base_url: str = "http://127.0.0.1:7070",
        database: str = "",
        api_key: str = "",
        token: str = "",
        timeout: float = 10.0,
        transport: Optional[TransportFn] = None,
    ) -> None:
        self.base_url = base_url.rstrip("/")
        self.database = database.strip()
        self.api_key = api_key.strip()
        self.token = token.strip()
        self.timeout = timeout
        self._transport = transport or _urllib_transport

    def use_database(self, name: str) -> "QuickClient":
        self.database = name.strip()
        return self

    def set_api_key(self, api_key: str) -> "QuickClient":
        self.api_key = api_key.strip()
        return self

    def set_token(self, token: str) -> "QuickClient":
        self.token = token.strip()
        return self

    def login(self, username: str, password: str) -> LoginResult:
        data = self._request("POST", "/api/v1/auth/login", {"username": username, "password": password})
        self.token = data["token"]
        return LoginResult(
            token=data["token"],
            token_type=data.get("token_type", "Bearer"),
            username=data.get("username", username),
            role=data.get("role", ""),
            allowed_databases=data.get("allowed_databases", []),
        )

    def health(self) -> Dict[str, Any]:
        return self._request("GET", "/healthz")

    def create_database(self, name: str) -> Dict[str, Any]:
        return self._request("POST", "/api/v1/databases", {"name": name})

    def drop_database(self, name: str) -> None:
        self._request("DELETE", f"/api/v1/databases/{quote(name, safe='')}")

    def list_databases(self) -> List[Dict[str, Any]]:
        data = self._request("GET", "/api/v1/databases")
        return data.get("databases", [])

    def create_table(self, table: str, database: Optional[str] = None) -> Dict[str, Any]:
        db = self._require_database(database)
        return self._request("POST", f"/api/v1/databases/{quote(db, safe='')}/tables", {"name": table})

    def drop_table(self, table: str, database: Optional[str] = None) -> None:
        db = self._require_database(database)
        self._request(
            "DELETE",
            f"/api/v1/databases/{quote(db, safe='')}/tables/{quote(table, safe='')}",
        )

    def list_tables(self, database: Optional[str] = None) -> List[Dict[str, Any]]:
        db = self._require_database(database)
        data = self._request("GET", f"/api/v1/databases/{quote(db, safe='')}/tables")
        return data.get("tables", [])

    def insert(self, table: str, key: str, value: Any, database: Optional[str] = None) -> Record:
        db = self._require_database(database)
        data = self._request(
            "POST",
            f"/api/v1/databases/{quote(db, safe='')}/tables/{quote(table, safe='')}/records",
            {"key": key, "value": value},
        )
        return _to_record(data)

    def get(self, table: str, key: str, database: Optional[str] = None) -> Record:
        db = self._require_database(database)
        data = self._request(
            "GET",
            f"/api/v1/databases/{quote(db, safe='')}/tables/{quote(table, safe='')}/records/{quote(key, safe='')}",
        )
        return _to_record(data)

    def update(self, table: str, key: str, value: Any, database: Optional[str] = None) -> Record:
        db = self._require_database(database)
        data = self._request(
            "PUT",
            f"/api/v1/databases/{quote(db, safe='')}/tables/{quote(table, safe='')}/records/{quote(key, safe='')}",
            {"value": value},
        )
        return _to_record(data)

    def delete(self, table: str, key: str, database: Optional[str] = None) -> None:
        db = self._require_database(database)
        self._request(
            "DELETE",
            f"/api/v1/databases/{quote(db, safe='')}/tables/{quote(table, safe='')}/records/{quote(key, safe='')}",
        )

    def scan(self, table: str, database: Optional[str] = None) -> List[Record]:
        db = self._require_database(database)
        data = self._request(
            "GET",
            f"/api/v1/databases/{quote(db, safe='')}/tables/{quote(table, safe='')}/records",
        )
        return [_to_record(r) for r in data.get("records", [])]

    def query(
        self,
        sql: str,
        database: Optional[str] = None,
        params: Optional[List[Any]] = None,
    ) -> QueryResult:
        db = (database if database is not None else self.database).strip()
        payload: Dict[str, Any] = {"sql": sql}
        if params:
            payload["params"] = params
        if db:
            data = self._request(
                "POST",
                f"/api/v1/databases/{quote(db, safe='')}/query",
                payload,
            )
        else:
            data = self._request("POST", "/api/v1/query", payload)
        return _to_query_result(data)

    def prepare(self, sql: str, database: Optional[str] = None) -> PreparedStatement:
        db = (database if database is not None else self.database).strip()
        data = self._request("POST", "/api/v1/prepared", {"database": db, "sql": sql})
        return PreparedStatement(
            id=str(data["id"]),
            sql=str(data.get("sql", sql)),
            database=str(data.get("database", db)),
        )

    def execute_prepared(
        self,
        stmt_id: str,
        params: Optional[List[Any]] = None,
    ) -> QueryResult:
        payload = {"params": params} if params else {}
        data = self._request(
            "POST",
            f"/api/v1/prepared/{quote(stmt_id, safe='')}/execute",
            payload,
        )
        return _to_query_result(data)

    def close_prepared(self, stmt_id: str) -> None:
        self._request("DELETE", f"/api/v1/prepared/{quote(stmt_id, safe='')}")

    def replication_status(self) -> Dict[str, Any]:
        return self._request("GET", "/api/v1/replication/status")

    def begin_transaction(self, isolation_level: str = "") -> QuickTransaction:
        body = {"isolation_level": isolation_level} if isolation_level.strip() else None
        data = self._request("POST", "/api/v1/transactions", body)
        return QuickTransaction(
            client=self,
            transaction_id=int(data["transaction_id"]),
            isolation_level=data.get("isolation_level", "SERIALIZABLE"),
            state=data.get("state", "ACTIVE"),
        )

    def _require_database(self, override: Optional[str]) -> str:
        db = (override if override is not None else self.database).strip()
        if not db:
            raise ValueError("quickdb: no database selected; call use_database() or pass database")
        return db

    def _request(self, method: str, path: str, body: Optional[Any] = None) -> Dict[str, Any]:
        headers: Dict[str, str] = {}
        payload: Optional[bytes] = None
        if body is not None:
            headers["Content-Type"] = "application/json"
            payload = json.dumps(body).encode("utf-8")
        if self.api_key:
            headers["X-API-Key"] = self.api_key
        elif self.token:
            headers["Authorization"] = f"Bearer {self.token}"

        status, raw = self._transport(method, f"{self.base_url}{path}", headers, payload, self.timeout)
        text = raw.decode("utf-8", errors="replace")

        if status >= 400:
            code = ""
            message = text or f"HTTP {status}"
            try:
                parsed = json.loads(text)
                err_obj = parsed.get("error", {})
                if isinstance(err_obj, dict) and err_obj.get("message"):
                    code = str(err_obj.get("code", ""))
                    message = str(err_obj["message"])
            except Exception:
                pass
            raise QuickError(status, code, message)

        if not text.strip():
            return {}
        return json.loads(text)


def _urllib_transport(
    method: str,
    url: str,
    headers: Dict[str, str],
    body: Optional[bytes],
    timeout: float,
) -> Tuple[int, bytes]:
    req = Request(url=url, data=body, headers=headers, method=method)
    try:
        with urlopen(req, timeout=timeout) as resp:
            return int(resp.status), resp.read()
    except HTTPError as err:
        return int(err.code), err.read()
    except URLError as err:
        if isinstance(err.reason, (TimeoutError, socket.timeout)):
            raise QuickTimeoutError(timeout) from err
        raise
    except (TimeoutError, socket.timeout) as err:
        raise QuickTimeoutError(timeout) from err


def _to_record(data: Dict[str, Any]) -> Record:
    return Record(
        database=data.get("database", ""),
        table=data.get("table", ""),
        key=data.get("key", ""),
        value=data.get("value"),
        lsn=int(data.get("lsn", 0)),
        updated_at=data.get("updated_at", ""),
    )


def _to_query_result(data: Dict[str, Any]) -> QueryResult:
    return QueryResult(
        columns=data.get("columns") or [],
        rows=data.get("rows") or [],
        rows_affected=int(data.get("rows_affected", 0)),
        plan=data.get("plan", ""),
        message=data.get("message", ""),
        duration_ms=float(data.get("duration_ms", 0.0)),
    )
