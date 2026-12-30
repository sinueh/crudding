import os
from pathlib import Path

import psycopg2
from psycopg2.extras import RealDictCursor

def get_postgres_connection():
    """Retorna uma conexão ativa com o banco PostgreSQL."""
    database_url = os.getenv("DATABASE_URL")
    if database_url:
        return psycopg2.connect(database_url, cursor_factory=RealDictCursor)

    return psycopg2.connect(
        host=os.getenv("DB_HOST", "localhost"),
        port=os.getenv("DB_PORT", "5432"),
        user=os.getenv("DB_USER", "postgres"),
        password=os.getenv("DB_PASSWORD", "postgres"),
        dbname=os.getenv("DB_NAME", "app"),
        cursor_factory=RealDictCursor,
    )


get_connection = get_postgres_connection


def run_migrations(migrations_dir: str = "migrations") -> None:
    """Aplica, em ordem alfabética, os *.up.sql de migrations_dir que ainda não
    estão na tabela schema_migrations e registra cada um: nada roda duas vezes."""
    path = Path(migrations_dir)
    if not path.is_dir():
        return
    conn = get_connection()
    try:
        with conn.cursor() as cur:
            cur.execute("CREATE TABLE IF NOT EXISTS schema_migrations (version VARCHAR(255) PRIMARY KEY, applied_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP)")
            conn.commit()
            for sql_file in sorted(path.glob("*.up.sql")):
                cur.execute("SELECT 1 FROM schema_migrations WHERE version = %s", (sql_file.name,))
                if cur.fetchone():
                    continue
                cur.execute(sql_file.read_text(encoding="utf-8"))
                cur.execute("INSERT INTO schema_migrations (version) VALUES (%s)", (sql_file.name,))
                conn.commit()
    except Exception:
        conn.rollback()
        raise
    finally:
        conn.close()


if __name__ == "__main__":
    run_migrations()
