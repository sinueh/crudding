from fastapi import APIRouter, Depends, HTTPException, status

from src.app.auth.middlewares import get_current_user
from src.app.auth.schemas import (
    AuthResponse,
    LoginRequest,
    RegisterRequest,
    UserResponse,
)
from src.app.auth import service

router = APIRouter(prefix="/auth", tags=["Auth"])


def _http(exc: service.AuthError) -> HTTPException:
    return HTTPException(status_code=exc.status, detail=exc.detail)


@router.post("/register", response_model=UserResponse, status_code=status.HTTP_201_CREATED)
def register(payload: RegisterRequest):
    try:
        return service.register(payload.email, payload.password)
    except service.AuthError as exc:
        raise _http(exc) from exc


@router.post("/login", response_model=AuthResponse)
def login(payload: LoginRequest):
    try:
        return service.login(payload.email, payload.password)
    except service.AuthError as exc:
        raise _http(exc) from exc


@router.get("/me", response_model=UserResponse)
def me(current_user: dict = Depends(get_current_user)):
    try:
        return service.me(current_user)
    except service.AuthError as exc:
        raise _http(exc) from exc
