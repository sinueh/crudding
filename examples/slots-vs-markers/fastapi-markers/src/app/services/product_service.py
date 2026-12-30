from dataclasses import asdict

from src.app.models.product import Product, ProductIn, ProductOut, ProductPatch
from src.app.repositories.product_repository import ProductRepository


def _present(item: Product) -> dict:
    return ProductOut.model_validate(asdict(item)).model_dump(mode="json")


class ProductService:
    def __init__(self, repository: ProductRepository):
        self.repository = repository

    def list_all(self) -> list[dict]:
        return [_present(item) for item in self.repository.find_all()]

    def get(self, item_id: int) -> dict | None:
        item = self.repository.find_by_id(item_id)
        return _present(item) if item is not None else None

    def create(self, payload: dict) -> dict:
        data = ProductIn.model_validate(payload).model_dump()
        return _present(self.repository.save(Product(**data)))

    def update(self, item_id: int, payload: dict) -> dict | None:
        changes = ProductPatch.model_validate(payload).model_dump(exclude_unset=True)
        item = self.repository.find_by_id(item_id)
        if item is None:
            return None
        for column, value in changes.items():
            setattr(item, column, value)
        return _present(self.repository.save(item))

    def delete(self, item_id: int) -> bool:
        return self.repository.delete(item_id)


_service = ProductService(ProductRepository())

list_all = _service.list_all
get = _service.get
create = _service.create
update = _service.update
delete = _service.delete
