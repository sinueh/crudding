# Comparação: Markers vs Slots (Python + FastAPI)

Os dois projetos nesta pasta foram gerados com **exatamente os mesmos comandos**:

```sh
base -- db postgres -- auth \
  -- crud category name:str roles:admin read:public \
  -- crud product category:ref name:str price:decimal:min=0 stock:int:min=0 roles:admin read:public
```

- `fastapi-markers/` — usa o formato atual (`inserts` + `marker` nos `.crud`, comentários `# crudding:...` nos arquivos gerados).
- `fastapi-slots/` — usa o protótipo de **`slots`** (`{{slot "..."}}` só nos `.tmpl`, campo `"slots"` nos `.crud`, zero comentários de marker nos arquivos gerados).

---

## Principais arquivos para comparar lado a lado

### 1. Receitas (`.crud`)

| Arquivo | Com Markers (`fastapi-markers/.crudding/commands/`) | Com Slots (`fastapi-slots/.crudding/commands/`) |
| :--- | :--- | :--- |
| `base.crud` | cria `main.py` e `config.py` com `# crudding:...` | cria `main.py`, `config.py` e `.env.example` a partir de `.tmpl` com `{{slot "..."}}` |
| `handler.crud` | `inserts` com `into` + `marker` (`# crudding:imports`, `# crudding:routes`) | `slots` só com o nome do slot (`imports`, `routes`) — sem `into` e sem `marker` |
| `db.crud` | `inserts` com `into` + `marker` (`# crudding:db-config`) | `slots` só com `"db-config"` |
| `auth.crud` | `inserts` com `into` + `marker` + `create` para `.env.example` | `slots` com `imports`, `routes` e `env` |
| `compose.crud` | `inserts` com `create` embutindo `# crudding:compose-*` | `files` (`docker-compose.yml.tmpl`) + `slots` (`compose-services`, `compose-volumes`, `env`) |

### 2. Templates (`.tmpl`)

- `base/fastapi.py.tmpl`: `# crudding:imports` / `# crudding:routes` → `{{slot "imports"}}` / `{{slot "routes"}}`
- `base/config.py.tmpl`: `# crudding:db-config` → `{{slot "db-config"}}`
- `compose/docker-compose.yml.tmpl` e `base/env.example.tmpl`: novos `.tmpl` limpos com `{{slot "..."}}`

### 3. Código gerado no projeto

Compare diretamente:

```sh
diff -u examples/slots-vs-markers/fastapi-markers/src/app/main.py \
        examples/slots-vs-markers/fastapi-slots/src/app/main.py

diff -u examples/slots-vs-markers/fastapi-markers/src/app/config/config.py \
        examples/slots-vs-markers/fastapi-slots/src/app/config/config.py

diff -u examples/slots-vs-markers/fastapi-markers/docker-compose.yml \
        examples/slots-vs-markers/fastapi-slots/docker-compose.yml

diff -u examples/slots-vs-markers/fastapi-markers/.env.example \
        examples/slots-vs-markers/fastapi-slots/.env.example

diff -u examples/slots-vs-markers/fastapi-markers/.crudding/lock.json \
        examples/slots-vs-markers/fastapi-slots/.crudding/lock.json
```

---

## Como testar ao vivo na branch `poc/slots-vs-markers`

Você pode adicionar e remover CRUDs em qualquer um dos dois projetos para ver o comportamento:

```sh
# Adicionar um CRUD novo no projeto com slots
(cd examples/slots-vs-markers/fastapi-slots && go run ../../../cmd/crudding add crud order total:decimal)

# Remover o CRUD (main.py volta exatamente ao estado anterior, sem markers)
(cd examples/slots-vs-markers/fastapi-slots && go run ../../../cmd/crudding remove crud order)

# Rodar os testes automatizados (incluindo migração v1 markers -> v2 slots -> v3 sintaxe nova)
go test -v ./internal/test -run TestSlots
```
