from contextlib import closing
from uuid import UUID

from psycopg2 import IntegrityError

from src.app.config.postgres import get_connection

from src.app.models.product import Product, ProductConflictError


_COLUMNS = ("category_id", "name", "price", "stock", )
_SELECT = 'SELECT "id", "category_id", "name", "price", "stock" FROM "product" ORDER BY "id"'
_SELECT_ONE = 'SELECT "id", "category_id", "name", "price", "stock" FROM "product" WHERE "id" = %s'
_INSERT = 'INSERT INTO "product" ("category_id", "name", "price", "stock") VALUES (%s, %s, %s, %s) RETURNING "id"'
_UPDATE = 'UPDATE "product" SET "category_id" = %s, "name" = %s, "price" = %s, "stock" = %s WHERE "id" = %s'
_DELETE = 'DELETE FROM "product" WHERE "id" = %s'


def _connect():
    return get_connection()


def _execute(query: str, params: tuple = (), fetch: bool = False) -> tuple[list[dict], int, int | None]:
    """Executa query numa conexão nova; devolve (linhas, rowcount, lastrowid)."""
    with closing(_connect()) as connection:
        cursor = connection.cursor()
        try:
            cursor.execute(query, params)
            rows = []
            if fetch:
                columns = [column[0] for column in cursor.description]
                rows = [row if isinstance(row, dict) else dict(zip(columns, row)) for row in cursor.fetchall()]
            connection.commit()
            return rows, cursor.rowcount, cursor.lastrowid
        except IntegrityError as exc:
            connection.rollback()
            # Sem o texto do banco, que traz nomes de tabelas e constraints; ele fica em __cause__.
            raise ProductConflictError("product: operação recusada pelo banco (referência inexistente, registro em uso ou valor repetido)") from exc
        finally:
            cursor.close()


def _param(value):
    if isinstance(value, UUID):
        return str(value)
    return value


def _params(data: dict) -> tuple:
    return tuple(_param(data[column]) for column in _COLUMNS)


def _select_all() -> list[dict]:
    rows, _, _ = _execute(_SELECT, fetch=True)
    return rows


def _select_one(item_id: int) -> dict | None:
    rows, _, _ = _execute(_SELECT_ONE, (item_id,), fetch=True)
    return rows[0] if rows else None


def _insert(data: dict) -> int:
    rows, _, _ = _execute(_INSERT, _params(data), fetch=True)
    return rows[0]["id"]


def _update(item_id: int, data: dict) -> None:
    _execute(_UPDATE, _params(data) + (item_id,))


def _delete(item_id: int) -> bool:
    _, count, _ = _execute(_DELETE, (item_id,))
    return count > 0


class ProductRepository:
    """Acesso a dados de product."""

    def save(self, item: Product) -> Product:
        data = {column: getattr(item, column) for column in _COLUMNS}
        if item.id is None:
            item.id = _insert(data)
        else:
            _update(item.id, data)
        # Relê o registro para devolver os valores como o banco gravou (ex.: decimais).
        return self.find_by_id(item.id) or item

    def find_by_id(self, item_id: int) -> Product | None:
        row = _select_one(item_id)
        return Product(**row) if row is not None else None

    def find_all(self) -> list[Product]:
        return [Product(**row) for row in _select_all()]

    def delete(self, item_id: int) -> bool:
        return _delete(item_id)
