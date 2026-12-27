# Campos tipados (`campo:tipo[?]`)

Usados por `crud`, `model` e `migration`, em Go e Python. Cada campo vira coluna, campo do model, campo dos corpos de criação e alteração, validação e entrada no teste.

| Tipo | SQL (postgres / mysql) | Observação |
| :--- | :--- | :--- |
| `str` | `VARCHAR(255)` | validado com tamanho máximo 255 |
| `text` | `TEXT` | |
| `int` | `INTEGER` / `INT` | |
| `float` | `DOUBLE PRECISION` / `DOUBLE` | |
| `decimal` | `NUMERIC(12, 2)` / `DECIMAL(12, 2)` | use para dinheiro |
| `bool` | `BOOLEAN` | |
| `date` | `DATE` | formato `AAAA-MM-DD` |
| `datetime` | `TIMESTAMPTZ` / `DATETIME(6)` | ISO-8601 |
| `uuid` | `UUID` / `CHAR(36)` | |
| `ref` | `BIGINT` + `FOREIGN KEY` | `store:ref` → coluna `store_id` → `store.id` |
| `owner` | FK para `users` | `author:owner` → coluna `author_id`, preenchida com o usuário logado e nunca aceita no corpo; no máximo um por model |

- `?` no fim (`image_url:str?`) torna o campo opcional (`NULL`). `owner` não pode ser opcional.
- `id` é gerado sozinho; não o declare. Não há timestamps automáticos: declare `created_at:datetime` se precisar.
- Em `ref` e `owner`, escreva o nome sem `_id`.
- `user:ref` aponta para a tabela `users` do `auth`, com o valor vindo do corpo da requisição.

## Nomes

`snake_case`, começando por letra. São recusadas as palavras reservadas da linguagem e os nomes que quebrariam o código gerado (ex.: um model `main`, ou `item_test` em Go).

## Relações

Com banco SQL, o model citado em `ref` precisa da migração dele antes; num lote, ponha-o primeiro:

```sh
crudding add crud store name:str -- crud product store:ref name:str price:decimal
```

Um model pode citar a si mesmo (`crud category name:str category:ref?`). Criar com um `ref` inexistente, ou apagar um registro ainda citado, responde 409.

## Migrações

- `migrations/NNNNNN_create_<nome>.up.sql` e `.down.sql`, criadas pelo comando `migration` quando há postgres ou mysql.
- Cada uma roda uma vez (tabela `schema_migrations`). Para mudar uma tabela, crie outra migração em vez de editar a antiga.
- Go aplica ao subir a API. Python: `python -m src.app.config.config` (`src.config.config` no `flat`). Node: `runMigrations()` em `src/database.{js,ts}`.
- `remove` mantém os arquivos, porque podem já ter sido aplicados. Se não foram, apague-os; se foram, crie uma migração com `DROP TABLE`.
