
import os
import uuid

import pytest
from fastapi.testclient import TestClient

from src.app.main import app
from src.app.auth.security import create_access_token
from src.app.auth import service as auth_service

client = TestClient(app)
os.environ.setdefault("JWT_SECRET", "segredo-usado-somente-nos-testes")
BASE = "/category/"
PAYLOAD = {"name": "sample name"}


def request(method: str, path: str, body: dict | None = None, token: str | None = None) -> tuple[int, object]:
    """Faz a requisição e devolve (status, JSON da resposta ou None)."""
    headers = {"Authorization": f"Bearer {token}"} if token else {}
    response = client.request(method, path, json=body, headers=headers)
    return response.status_code, response.json() if response.content else None


def item(item_id: int) -> str:
    return f"{BASE}{item_id}"


@pytest.fixture(scope="module", autouse=True)
def _database():
    """Os testes usam o banco configurado: pulados se ele estiver fora do ar."""
    try:
        from src.app.config.postgres import run_migrations

        run_migrations()
    except Exception as exc:  # noqa: BLE001
        pytest.skip(f"banco de dados indisponível: {exc}")


def _token() -> str:
    """Cadastra um usuário de teste e devolve um token com o papel exigido."""
    user = auth_service.register(f"{uuid.uuid4()}@example.com", "password123")
    return create_access_token(user["id"], user["email"], "admin")[0]


@pytest.fixture(scope="module")
def token() -> str:
    return _token()


def test_requires_authentication():
    status, _ = request("GET", BASE)  # a leitura é pública
    assert status == 200
    status, _ = request("POST", BASE, {})
    assert status == 401


def test_create_rejects_missing_fields(token):
    status, _ = request("POST", BASE, {}, token)
    assert status == 422


def test_get_missing_returns_404(token):
    status, _ = request("GET", item(999999999), token=token)
    assert status == 404


def test_crud(token):
    status, created = request("POST", BASE, PAYLOAD, token=token)
    assert status == 201, created
    item_id = created["id"]

    status, _ = request("GET", item(item_id), token=token)
    assert status == 200
    status, items = request("GET", BASE, token=token)
    assert any(row["id"] == item_id for row in items)

    status, updated = request("PATCH", item(item_id), {"name": "updated name"}, token=token)
    assert status == 200, updated

    status, _ = request("DELETE", item(item_id), token=token)
    assert status == 204
    status, _ = request("GET", item(item_id), token=token)
    assert status == 404
