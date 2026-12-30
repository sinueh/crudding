from fastapi import APIRouter, HTTPException, Response, status
import src.app.services.category_service as service
from src.app.models.category import CategoryConflictError, CategoryIn, CategoryOut, CategoryPatch

router = APIRouter()


def _not_found(item_id: int) -> HTTPException:
    return HTTPException(status_code=status.HTTP_404_NOT_FOUND, detail=f"Category {item_id} not found")


def _conflict(exc: CategoryConflictError) -> HTTPException:
    return HTTPException(status_code=status.HTTP_409_CONFLICT, detail=str(exc))


@router.get("/", response_model=list[CategoryOut])
def list_all():
    return service.list_all()


@router.get("/{item_id}", response_model=CategoryOut)
def get_by_id(item_id: int):
    item = service.get(item_id)
    if item is None:
        raise _not_found(item_id)
    return item


@router.post("/", response_model=CategoryOut, status_code=status.HTTP_201_CREATED)
def create(payload: CategoryIn):
    try:
        return service.create(payload.model_dump())
    except CategoryConflictError as exc:
        raise _conflict(exc) from exc


@router.patch("/{item_id}", response_model=CategoryOut)
def update(item_id: int, payload: CategoryPatch):
    try:
        item = service.update(item_id, payload.model_dump(exclude_unset=True))
    except CategoryConflictError as exc:
        raise _conflict(exc) from exc
    if item is None:
        raise _not_found(item_id)
    return item


@router.delete("/{item_id}", status_code=status.HTTP_204_NO_CONTENT)
def delete(item_id: int):
    try:
        deleted = service.delete(item_id)
    except CategoryConflictError as exc:
        raise _conflict(exc) from exc
    if not deleted:
        raise _not_found(item_id)
    return Response(status_code=status.HTTP_204_NO_CONTENT)
