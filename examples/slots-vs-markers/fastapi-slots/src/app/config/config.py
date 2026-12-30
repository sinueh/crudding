# Gerado pelo crudding (slots). Não edite este arquivo à mão.
# Para alterar, edite .crudding/commands/base/config.py.tmpl ou use comandos crudding.

import os


class Config:
    PORT: int = int(os.getenv("PORT", "8000"))
    ENV: str = os.getenv("APP_ENV", "development")
    DATABASE_URL: str = os.getenv(
        "DATABASE_URL",
        f"postgresql://{os.getenv('DB_USER', 'postgres')}:{os.getenv('DB_PASSWORD', 'postgres')}@"
        f"{os.getenv('DB_HOST', 'localhost')}:{os.getenv('DB_PORT', '5432')}/{os.getenv('DB_NAME', 'app')}",
    )


config = Config()
