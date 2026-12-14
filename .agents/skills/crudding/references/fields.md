# Campos tipados (`crudding add endpoint <nome> campo:tipo[?] ...`)

Disponível em Go e Python. Cada `nome:tipo` vira coluna, campo do model, campo dos DTOs de criação e atualização, validação e entrada no teste gerado.

## Tipos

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

`?` no fim (`image_url:str?`) torna o campo opcional (`NULL`). A coluna `id` é gerada sozinha; não declare `id`. Não há timestamps automáticos: declare `created_at:datetime` se precisar.

## Nomes

- `snake_case`, começando por letra.
- Palavras reservadas da linguagem são recusadas, tanto no nome do endpoint quanto nos campos.
- `template` é reservado para o endpoint de exemplo.

## Ordem e relações

O endpoint citado em `ref` precisa já existir: crie os referenciados antes (ex.: `cart` e `product` antes de `cart_item`), para que as chaves estrangeiras apontem para tabelas que já existem.

Com autenticação configurada, `user:ref` aponta para a tabela de usuários do `add auth`, e `--owner` já adiciona esse campo.

## Armazenamento e migrações

- Com `postgres` ou `mysql` no projeto, gera `migrations/NNNNNN_create_<nome>.up.sql` e `.down.sql` e acesso via SQL. Sem banco SQL, gera armazenamento em memória.
- Cada migração roda uma vez (tabela `schema_migrations`). Para alterar uma tabela depois, crie uma migração nova em vez de editar a antiga.
- `remove endpoint` mantém as migrações, porque podem já ter sido aplicadas.
- Os campos não ficam no `project.crud`. Depois da criação, mudanças de campo são feitas à mão no model, nos DTOs e numa migração nova.
