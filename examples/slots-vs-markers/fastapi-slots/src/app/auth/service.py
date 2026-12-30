"""Regras de autenticação, independentes do framework web.

Os usuários ficam na tabela users
quando o projeto tem postgres ou mysql; sem banco, ficam em memória.
"""
import hashlib
import uuid
from contextlib import closing
from datetime import datetime, timezone

from src.app.auth.security import (
    create_access_token,
    hash_password,
    verify_password,
)
from src.app.config.postgres import get_connection

# Papel de quem se cadastra pelo /auth/register. Outros papéis (ex.: admin)
# são atribuídos direto no banco, nunca pelo próprio usuário.
DEFAULT_ROLE = "user"


class AuthError(Exception):
    """Falha de autenticação com o status HTTP da resposta."""

    def __init__(self, status: int, detail: str):
        super().__init__(detail)
        self.status = status
        self.detail = detail


def _now() -> datetime:
    return datetime.now(timezone.utc)


def _connect():
    return get_connection()


def _query(sql: str, params: tuple = (), fetch: bool = False) -> list[dict]:
    with closing(_connect()) as connection:
        cursor = connection.cursor()
        try:
            cursor.execute(sql, params)
            rows = []
            if fetch:
                columns = [column[0] for column in cursor.description]
                rows = [row if isinstance(row, dict) else dict(zip(columns, row)) for row in cursor.fetchall()]
            connection.commit()
            return rows
        except Exception:
            connection.rollback()
            raise
        finally:
            cursor.close()


def _find_user(column: str, value: str) -> dict | None:
    rows = _query(f"SELECT id, email, password_hash, role, created_at FROM users WHERE {column} = %s", (value,), fetch=True)
    return rows[0] if rows else None


def _save_user(user: dict) -> None:
    _query(
        "INSERT INTO users (id, email, password_hash, role, created_at, updated_at) VALUES (%s, %s, %s, %s, %s, %s)",
        (user["id"], user["email"], user["password_hash"], user["role"], user["created_at"], user["created_at"]),
    )


def _public(user: dict) -> dict:
    created_at = user.get("created_at")
    return {
        "id": user["id"],
        "email": user["email"],
        "role": user["role"],
        "created_at": created_at.isoformat() if isinstance(created_at, datetime) else created_at,
    }


def _tokens(user: dict) -> dict:
    token, expires_in = create_access_token(user["id"], user["email"], user["role"])
    response = {"access_token": token, "token_type": "Bearer", "expires_in": expires_in}
    return response


def _hash(token: str) -> str:
    return hashlib.sha256(token.encode("utf-8")).hexdigest()


def register(email: str, password: str) -> dict:
    email = (email or "").strip().lower()
    if "@" not in email or len(password or "") < 8:
        raise AuthError(400, "email inválido ou senha com menos de 8 caracteres")
    if _find_user("email", email) is not None:
        raise AuthError(409, "email já cadastrado")
    user = {
        "id": str(uuid.uuid4()),
        "email": email,
        "password_hash": hash_password(password),
        "role": DEFAULT_ROLE,
        "created_at": _now(),
    }
    _save_user(user)
    return _public(user)


def login(email: str, password: str) -> dict:
    user = _find_user("email", (email or "").strip().lower())
    if user is None or not verify_password(password or "", user["password_hash"]):
        raise AuthError(401, "credenciais inválidas")
    return _tokens(user)


def me(current_user: dict) -> dict:
    user = _find_user("id", current_user.get("user_id", ""))
    if user is None:
        raise AuthError(404, "usuário não encontrado")
    return _public(user)
