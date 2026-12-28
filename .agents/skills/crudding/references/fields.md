# Campos tipados (`campo:tipo[?][:min=N][:unique]`)

Usados por `crud`, `model` e `migration`, em Go, Python e Node. Cada campo vira coluna, campo do model, campo dos corpos de criação e alteração, validação e entrada no teste.

| Tipo | SQL (postgres / mysql) | Observação |
| :--- | :--- | :--- |
| `str` | `VARCHAR(255)` | validado com tamanho máximo 255 |
| `text` | `TEXT` | |
| `int` | `INTEGER` / `INT` | |
| `float` | `DOUBLE PRECISION` / `DOUBLE` | |
| `decimal` | `NUMERIC(12, 2)` / `DECIMAL(12, 2)` | use para dinheiro; em Node é um `number`, então arredonde os totais a 2 casas |
| `bool` | `BOOLEAN` | |
| `date` | `DATE` | formato `AAAA-MM-DD` |
| `datetime` | `TIMESTAMPTZ` / `DATETIME(6)` | ISO-8601 |
| `uuid` | `UUID` / `CHAR(36)` | |
| `ref` | `BIGINT` + `FOREIGN KEY` | `store:ref` → coluna `store_id` → `store.id` |
| `owner` | FK para `users` | `author:owner` → coluna `author_id`, preenchida com o usuário logado e nunca aceita no corpo; no máximo um por model |

- `?` no fim (`image_url:str?`) torna o campo opcional (`NULL`). `owner` não pode ser opcional.
- `:min=N` (`stock:int:min=0`, `price:decimal:min=0`), em `int`, `float` e `decimal`: recusa valores menores na API (400 em Go e Node, 422 em Python) e no banco (`CHECK`).
- `:unique` (`sku:str:unique`), em `str`, `int`, `date`, `uuid`, `ref` e `owner`: um valor repetido responde 409. Se o model tem `owner`, vale entre os registros do mesmo dono: `cart_item buyer:owner product:ref:unique` impede o mesmo produto duas vezes no carrinho de alguém. Em `buyer:owner:unique`, cada usuário tem um registro só.
- `id` é gerado sozinho; não o declare. Não há timestamps automáticos: declare `created_at:datetime` se precisar.
- Em `ref` e `owner`, escreva o nome sem `_id`.
- `user:ref` aponta para a tabela `users` do `auth`, com o valor vindo do corpo da requisição.

## Nomes

`snake_case`, começando por letra. São recusadas as palavras reservadas da linguagem e os nomes que quebrariam o código gerado (ex.: um model `main`, ou `item_test` em Go). Um model também não pode ter o nome de uma tabela que já tem dono: `users` e `refresh_tokens` (do `auth`) e `schema_migrations`. Com banco SQL, os nomes da migração (tabela, colunas e constraints como `fk_<tabela>_<campo>`) precisam caber no limite do banco: 63 caracteres no Postgres e 64 no MySQL.

## Relações

Com banco SQL, o model citado em `ref` precisa da migração dele antes; num lote, ponha-o primeiro:

```sh
crudding add crud store name:str -- crud product store:ref name:str price:decimal
```

Um model pode citar a si mesmo (`crud category name:str category:ref?`). Criar com um `ref` inexistente, ou apagar um registro ainda citado, responde 409, com uma mensagem fixa: o texto do banco, que traz nomes de tabelas e constraints, não sai na resposta.

## Migrações

- `migrations/NNNNNN_create_<nome>.up.sql` e `.down.sql`, criadas pelo comando `migration` quando há postgres ou mysql.
- Cada uma roda uma vez (tabela `schema_migrations`). Para mudar uma tabela, crie outra migração em vez de editar a antiga.
- Go e Node aplicam ao subir a API. Python: `python -m src.app.config.postgres`, ou `.mysql` (`src.config.postgres` no `flat`).
- `remove` mantém os arquivos, porque podem já ter sido aplicados. Se não foram, apague-os; se foram, crie uma migração com `DROP TABLE`.
