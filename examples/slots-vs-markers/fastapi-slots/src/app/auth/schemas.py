from datetime import datetime
from typing import Optional
from pydantic import BaseModel


# Email e senha são validados em service.py (igual em todo framework);
# o papel nunca vem do cadastro.
class RegisterRequest(BaseModel):
    email: str
    password: str


class LoginRequest(BaseModel):
    email: str
    password: str



class AuthResponse(BaseModel):
    access_token: str
    token_type: str = "Bearer"
    expires_in: int



class UserResponse(BaseModel):
    id: str
    email: str
    role: str
    created_at: Optional[datetime] = None
