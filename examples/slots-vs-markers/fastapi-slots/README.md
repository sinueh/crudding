# fastapi-slots

API em Python (fastapi), arquitetura layered.

Uma pasta por camada em `src/app/`: `controllers` (HTTP) → `services` (regras) → `repositories` (dados), com as entidades em `models`.

## Rodar

```sh
python -m pip install -r requirements.txt
uvicorn src.app.main:app --reload
python -m pytest
```

## Crescer por peças

Cada comando acrescenta só o código dele e pode ser desfeito com `crudding remove`:

```sh
crudding add db postgres
crudding add auth --refresh
crudding add crud product name:str price:decimal
crudding commands          # tudo o que dá para adicionar
```

Os arquivos de montagem (`main.py`, `config.py`, `docker-compose.yml`, `.env.example`) são gerados a partir dos templates com `{{slot "..."}}` em `.crudding/commands/`.
