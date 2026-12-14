---
name: crudding
description: >-
  Use ao criar um projeto de API com a CLI crudding ou ao trabalhar num projeto
  gerado por ela (tem project.crud na raiz): adicionar ou remover endpoints CRUD
  com campos tipados, banco de dados, autenticação, inspecionar a stack ou
  salvar e reutilizar templates de projeto.
---

# crudding

CLI que gera o esqueleto de APIs CRUD tipadas em Go, Python e Node.

## Regras

1. **Sempre passe argumentos.** Sem argumentos a CLI abre menus interativos. Acrescente `--json` para receber um único objeto JSON (`created`, `modified`, `removed`, `edit`, `routes`, `next`, `warnings`).
2. **Rode dentro do projeto** (a CLI procura o `project.crud` no diretório atual e nos pais), exceto `new` e `template use`.
3. **A CLI só gera o CRUD básico por tabela.** Ao montar um sistema:
   - modele também as tabelas de relação (1:N e N:N) com `<entidade>:ref`. Exemplo: além de `cart` e `order`, crie `product`, `cart_item` e `order_item`;
   - depois de gerar, edite os arquivos listados em `edit` (service, handler/controller) para implementar regras de negócio, totais, validações de estoque, JOINs, transações e autorização.

## Criar projeto

```sh
crudding new n:<nome> l:<lang> [r:<runtime>] f:<framework> a:<arch> [d:<db>] [o:<orm>]
```

| `l:` | `r:` | `f:` | `o:` |
| :--- | :--- | :--- | :--- |
| `go` | — | `raw`, `gin`, `fiber`, `chi` | `none`, `gorm` |
| `python` | — | `raw`, `fastapi`, `django`, `flask` | `none`, `sqlalchemy` |
| `node` | `js`, `ts` (obrigatório) | `raw`, `express`, `fastify`, `nest` | `none`, `prisma`, `typeorm` |

- `a:` `flat`, `layered`, `modular`, `hexagonal`, `clean_arch` (todas as linguagens).
- `d:` `none`, `postgres`, `mysql`, `mongo`.

```sh
crudding new n:minha-api l:go f:gin a:hexagonal d:postgres
crudding new n:core-service l:python f:fastapi a:clean_arch d:postgres
crudding new n:ts-api l:node r:ts f:fastify a:modular
```

## Endpoints

```sh
crudding add endpoint <nome> [campo:tipo[?] ...] [--protected] [--roles <r1,r2>] [--owner]
crudding remove endpoint <nome>
```

**Crie vários endpoints num comando só**, separando-os com `--`. O lote é atômico: os citados em `ref` são criados primeiro, em qualquer ordem que você passar, e se um falhar nenhum é criado. As flags valem para o endpoint da parte em que aparecem.

```sh
crudding remove endpoint template && crudding add endpoint \
  store name:str -- \
  product store:ref name:str price:decimal stock:int image_url:str? -- \
  cart customer:str --owner -- \
  cart_item cart:ref product:ref quantity:int --json
```

- Tipos (Go e Python): `str`, `text`, `int`, `float`, `decimal`, `bool`, `date`, `datetime`, `uuid`, `ref`. `?` no fim torna o campo opcional. `store:ref` gera a coluna `store_id` com FK para `store.id`.
- Gera model, DTOs, acesso ao banco, handler, rotas, migração e teste. Sem campos, só copia o endpoint de exemplo trocando o nome.
- Disponível em Go e Python. Projetos Node ainda não têm `add/remove endpoint`: crie os endpoints à mão seguindo o exemplo gerado.
- O endpoint citado em `ref` precisa já existir ou estar no mesmo lote. `ref` circular no lote (`a` cita `b` e `b` cita `a`) é recusado.
- Os campos não ficam guardados no `project.crud`: para mudar um campo depois, edite model, schemas e crie uma migração nova à mão.
- `--protected` exige login, `--roles` restringe a papéis (RBAC) e `--owner` adiciona `user:ref` e filtra leitura e escrita pelo usuário logado. Os três exigem `crudding add auth` antes.
- `crudding remove endpoint template` limpa a rota `/template` de exemplo. Os moldes em `.crudding/template/` nunca são removidos, e o nome `template` não pode ser reusado.
- O `remove` apaga arquivos, rotas e teste, mesmo que outro endpoint referencie o removido. As migrações ficam.

Detalhes de tipos, SQL e migrações: [references/fields.md](references/fields.md).

## Banco de dados

```sh
crudding add db <postgres|mysql|mongo>
```

Cria ou atualiza `docker-compose.yml`, `.env.example` e `migrations/`, injeta a conexão e a função de migração e atualiza as dependências. As migrações rodam uma vez cada (tabela `schema_migrations`), então migrações novas não precisam de `IF NOT EXISTS`.

| Linguagem | Onde roda a migração |
| :--- | :--- |
| Go | `MigratePostgres`/`MigrateMySQL` em `config/config.go`, chamado ao subir a API |
| Python | `run_migrations()` em `config/config.py`; `python -m src.app.config.config` |
| Node | `runMigrations()` em `src/database.{js,ts}` |

## Autenticação

```sh
crudding add auth [jwt|session|api-key] [--roles "admin,user"] [--hasher bcrypt|argon2id] [--refresh-token]
```

Gera `User` (e `RefreshToken`), hashing de senha, `/auth/register`, `/auth/login`, `/auth/refresh`, `/auth/me`, middlewares `RequireAuth`/`RequireRoles` (`get_current_user` em Python) e migrações. O cadastro sempre cria papel `user`; outros papéis são atribuídos direto no banco.

## Inspecionar

```sh
crudding info --json   # stack, bancos, endpoints, rotas
crudding info draw     # arquitetura em ASCII
crudding stacks        # stacks suportadas
```

## Templates de projeto

Qualquer projeto, local ou num repositório git (`crudding template pull <url>`), pode virar um template reutilizável: [references/templates.md](references/templates.md).

## Comandos do projeto

Receitas em `.crudding/commands/<comando>.crud` viram comandos próprios do projeto (`crudding add <comando>`). Antes de escrever código repetitivo à mão, rode `crudding commands` para ver se o projeto já tem um: [references/commands.md](references/commands.md).

```sh
crudding commands
crudding add worker email_sender queue:emails --json
crudding remove worker email_sender
```
