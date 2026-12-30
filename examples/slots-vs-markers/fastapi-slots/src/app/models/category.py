from dataclasses import dataclass
from pydantic import BaseModel, Field, field_validator


class CategoryConflictError(Exception):
    """O banco recusou a operação (referência inexistente, registro em uso ou valor repetido)."""


@dataclass
class Category:
    name: str
    id: int | None = None


class CategoryIn(BaseModel):
    name: str = Field(max_length=255, pattern=r"^[^\x00]*$")


class CategoryPatch(BaseModel):
    name: str | None = Field(default=None, max_length=255, pattern=r"^[^\x00]*$")

    @field_validator("name")
    @classmethod
    def _required_not_null(cls, value):
        if value is None:
            raise ValueError("may not be null")
        return value


class CategoryOut(BaseModel):
    id: int
    name: str
