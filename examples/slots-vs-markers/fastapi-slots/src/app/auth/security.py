import os
import secrets
from datetime import datetime, timedelta, timezone
from typing import Optional, Tuple

import jwt
import bcrypt

JWT_ALGORITHM = "HS256"
ACCESS_TOKEN_EXPIRE_MINUTES = 15
REFRESH_TOKEN_EXPIRE_DAYS = 7


def _jwt_secret() -> str:
    """Sem um JWT_SECRET forte nenhum token é emitido nem aceito: com um valor
    padrão, qualquer um poderia assinar um token de administrador."""
    secret = os.getenv("JWT_SECRET", "")
    if len(secret) < 32:
        raise RuntimeError("defina JWT_SECRET com pelo menos 32 caracteres (ex.: openssl rand -hex 32)")
    return secret


def hash_password(password: str) -> str:
    # bcrypt considera só os primeiros 72 bytes da senha.
    return bcrypt.hashpw(password.encode("utf-8")[:72], bcrypt.gensalt()).decode("utf-8")


def verify_password(plain_password: str, hashed_password: str) -> bool:
    """Compara em tempo constante; hash inválido conta como senha errada."""
    try:
        return bcrypt.checkpw(plain_password.encode("utf-8")[:72], hashed_password.encode("utf-8"))
    except ValueError:
        return False


def create_access_token(user_id: str, email: str, role: str) -> Tuple[str, int]:
    expires_delta = timedelta(minutes=ACCESS_TOKEN_EXPIRE_MINUTES)
    expire = datetime.now(timezone.utc) + expires_delta
    payload = {
        "sub": user_id,
        "user_id": user_id,
        "email": email,
        "role": role,
        "exp": expire,
        "iat": datetime.now(timezone.utc),
    }
    encoded_jwt = jwt.encode(payload, _jwt_secret(), algorithm=JWT_ALGORITHM)
    return encoded_jwt, int(expires_delta.total_seconds())


def decode_access_token(token: str) -> Optional[dict]:
    try:
        payload = jwt.decode(token, _jwt_secret(), algorithms=[JWT_ALGORITHM])
        return payload
    except jwt.PyJWTError:
        return None


def generate_refresh_token() -> str:
    return secrets.token_hex(32)
