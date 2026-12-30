from dataclasses import dataclass
from decimal import Decimal
from pydantic import BaseModel, Field, field_validator


class ProductConflictError(Exception):
    """O banco recusou a operação (referência inexistente, registro em uso ou valor repetido)."""


@dataclass
class Product:
    category_id: int
    name: str
    price: Decimal
    stock: int
    id: int | None = None


class ProductIn(BaseModel):
    category_id: int = Field(gt=0, le=9223372036854775807)
    name: str = Field(max_length=255, pattern=r"^[^\x00]*$")
    price: Decimal = Field(max_digits=12, decimal_places=2, ge=Decimal("0"))
    stock: int = Field(le=2147483647, ge=0)


class ProductPatch(BaseModel):
    category_id: int | None = Field(default=None, gt=0, le=9223372036854775807)
    name: str | None = Field(default=None, max_length=255, pattern=r"^[^\x00]*$")
    price: Decimal | None = Field(default=None, max_digits=12, decimal_places=2, ge=Decimal("0"))
    stock: int | None = Field(default=None, le=2147483647, ge=0)

    @field_validator("category_id", "name", "price", "stock")
    @classmethod
    def _required_not_null(cls, value):
        if value is None:
            raise ValueError("may not be null")
        return value


class ProductOut(BaseModel):
    id: int
    category_id: int
    name: str
    price: Decimal
    stock: int
