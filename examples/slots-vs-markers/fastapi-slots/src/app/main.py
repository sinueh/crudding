# Gerado pelo crudding (slots). Não edite este arquivo à mão.
# Para alterar, edite .crudding/commands/base/fastapi.py.tmpl ou use comandos crudding.

from fastapi import FastAPI
from src.app.auth.handlers import router as auth_router
from src.app.controllers.category_controller import router as category_router
from fastapi import Depends
from src.app.auth.middlewares import require_on_write
from src.app.controllers.product_controller import router as product_router

app = FastAPI(title="fastapi-slots")


@app.get("/health")
def health() -> dict:
    return {"status": "ok"}


app.include_router(auth_router)
app.include_router(category_router, prefix="/category", tags=["Category"], dependencies=[Depends(require_on_write(["admin"]))])
app.include_router(product_router, prefix="/product", tags=["Product"], dependencies=[Depends(require_on_write(["admin"]))])

if __name__ == "__main__":
    import uvicorn

    uvicorn.run("src.app.main:app", host="127.0.0.1", port=8000, reload=True)
