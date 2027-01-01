---
name: crudding
description: >-
  Use ao criar um projeto de API com a CLI crudding ou ao trabalhar num projeto
  gerado por ela (tem project.crud na raiz): adicionar ou remover CRUDs e peças
  soltas (model, repository, service, handler, teste, migração), banco de dados
  e autenticação, inspecionar a stack, escrever comandos próprios ou guardar e
  usar projetos como template.
---

# crudding

CLI que monta APIs em Go, Python e Node por peças: cada comando acrescenta só o código dele e pode ser desfeito. Ela cuida do boilerplate (configuração, banco, rotas, autenticação, CRUD, testes); você escreve a regra de negócio.

## Regras

1. **Sempre passe argumentos.** `crudding` sozinho abre um menu interativo. Com `--json`, o resultado sai como um único objeto (`executed`, `created`, `modified`, `removed`, `edit`, `outline`, `routes`, `next`, `warnings`; em `update --all --json`, um objeto `{"command":"update","updates":[...]}`); num erro, o código de saída é 1 e o objeto traz `error` (no update parado por conflitos, também os `conflicts`).
2. **Rode dentro do projeto** (a CLI procura o `project.crud` no diretório atual e nos pais), exceto `new`, `init` e `template`.
3. **Antes de escrever código repetitivo à mão, rode `crudding commands`**: ele lista as peças que servem para este projeto, incluindo as próprias dele.
4. **Não edite à mão arquivos gerenciados por `{{slot "..."}}`** (`routes` em Go e Node, `main` em Python e Go/Node quando têm slots, `config`, `docker-compose.yml`, `.env.example`) se ainda for rodar `crudding add` ou `remove`: eles são re-renderizados a partir dos `.tmpl`. Para customizá-los sem perder nada, rode `crudding commands copy base` e edite o `.tmpl` em `.crudding/commands/base/`. Não edite `commands` no `project.crud` nem o `.crudding/lock.json`: é por eles que o `remove` e o `update` sabem o que cada comando fez. Os dois vão para o git.
5. **O crudding gera o CRUD básico por tabela.** Ao montar um sistema:
   - modele também as tabelas de relação com `<entidade>:ref` (ex.: `cart_item`, `order_item`);
   - use `crud` só no que o cliente da API cria e edita campo a campo. Uma tabela preenchida por uma ação (o pedido que nasce do carrinho, os itens dele) precisa só de `model` e `migration`; as rotas dela são regra de negócio, escritas à mão;
   - depois, edite os arquivos listados em `edit` (os services) para regras de negócio, totais, estoque, JOINs e transações.
6. **Não leia o projeto gerado.** O `outline` do `--json` já traz os models e as assinaturas dos repositories, dos services, do auth e dos helpers de teste. Os CRUDs seguem todos o mesmo padrão: abra só o que for alterar.
7. **Os `references/` são para quando precisar**: `commands.md` só para escrever receitas, `templates.md` só para templates de projeto.

## Criar projeto

```sh
crudding new n:<nome> l:<lang> f:<framework> a:<arch> [-- <comando> [args]]...
```

| `l:` | `f:` |
| :--- | :--- |
| `go` | `raw`, `gin`, `fiber`, `chi` |
| `python` | `raw`, `fastapi`, `django`, `flask` |
| `node` | `raw`, `express`, `fastify`, `nest` (sempre TypeScript) |

`a:` é `flat`, `layered`, `modular`, `hexagonal` ou `clean_arch`.

```sh
crudding new n:loja l:go f:gin a:layered --json -- \
  db postgres -- \
  auth --refresh -- \
  crud category name:str roles:admin read:public -- \
  crud product category:ref name:str price:decimal:min=0 stock:int:min=0 image_url:str? roles:admin read:public -- \
  crud cart_item buyer:owner product:ref:unique quantity:int:min=1 -- \
  model order buyer:owner total:decimal created_at:datetime -- migration order -- \
  model order_item order:ref product:ref unit_price:decimal quantity:int -- migration order_item
```

O `new` cria a pasta `<nome>/` dentro do diretório atual.

**Faça tudo num comando só**, separando com `--`. Os comandos rodam na ordem dada e é tudo ou nada: se um falhar, nada é criado. Quem é citado em `ref` vem antes.

## Peças

```sh
crudding add <comando> [args] [-- <comando> [args]]...
crudding add <comando> --help
```

| Comando | O que traz |
| :--- | :--- |
| `crud <nome> <campo:tipo>...` | todas as peças do model abaixo, em ordem |
| `model <nome> <campo:tipo>...` | entidade e corpos de requisição e resposta, com validação |
| `migration <nome>` | migração SQL da tabela (precisa de `db postgres` ou `db mysql`) |
| `repository <nome>` | acesso a dados: SQL com postgres/mysql, memória sem banco ou com mongo |
| `service <nome>` | regras de negócio, sobre o repository |
| `handler <nome>` | rotas HTTP, já registradas |
| `test <nome>` | testes das rotas |
| `db <postgres\|mysql\|mongo>` | conexão, migrações e docker-compose. Python aceita `orm:sqlalchemy` |
| `auth [--refresh]` | `/auth/register`, `/auth/login`, `/auth/me` (e `/auth/refresh`) com JWT e proteção de rotas. Python aceita `hasher:argon2id` |
| `compose <banco>` | só o docker-compose e o `.env.example` (o `db` já inclui) |
| `test-base`, `test-auth`, `test-db` | base dos testes em Go e Node; o `crud` já traz as que servem |

- `repository`, `service`, `handler` e `test` leem os campos do `model`; não os repita.
- `crud` e `handler` aceitam `--protected` (exige login) e `roles:admin,editor` (exige um dos papéis). Os dois precisam de `auth`. O cadastro sempre cria o papel `user`; os outros são dados direto no banco.
- Com `--protected` ou `roles`, acrescente `read:public` para deixar a leitura (GET) sem login. É o caso de um catálogo: `crud product ... roles:admin read:public`.
- `buyer:owner` grava o usuário logado em `buyer_id` e filtra tudo por ele: cada um só vê os próprios registros. Também exige `auth`.
- **Rode `db` antes dos `crud`**: um repository criado sem banco guarda em memória e não é convertido depois (a CLI avisa; refaça com `remove` e `add`).

Campos: `nome:tipo`, com tipo `str`, `text`, `int`, `float`, `decimal`, `bool`, `date`, `datetime`, `uuid`, `ref` ou `owner`. `?` no fim deixa opcional; `:min=N` e `:unique` limitam o valor (`stock:int:min=0`, `sku:str:unique`). SQL, relações e migrações: [references/fields.md](references/fields.md).

## Escrever uma rota à mão

Siga as camadas do projeto (o `layout` do `project.crud` diz onde fica cada uma) e registre a rota no arquivo de rotas em Go e Node ou no `main` em Python (se ainda for adicionar outros CRUDs depois, coloque-a no `.tmpl` de `.crudding/commands/base/` após `crudding commands copy base`, ou crie um comando próprio que use o slot `routes`). Em Go, `dbs...` e `authMiddleware` já existem ali. Em Node, a rota é `{ method, path, handler }`, igual em todo framework: o handler recebe `{ params, query, headers, body, user }` e devolve `{ status, body }`; use `parseBody(schema, request.body)` para validar, `throw new HttpError(status, mensagem)` para erros e `...protect([rota], { roles })` para exigir login. O id do usuário logado:

| | |
| :--- | :--- |
| gin | `c.GetString("userID")` |
| fiber | `c.Locals("userID").(string)` |
| chi e raw (Go) | `r.Context().Value(authmiddlewares.UserIDKey).(string)` |
| fastapi | `get_current_user(...)["user_id"]`, via `Depends` |
| flask, django e raw (Python) | `g`, `request` e `handler` `.current_user["user_id"]` |
| Node (todos) | `request.user.id` |

## Testar a regra de negócio (Go)

O `crud` deixa prontos, no pacote das rotas, os helpers para os seus testes. Não escreva outros:

```go
func TestCheckout(t *testing.T) {
	api := databaseAPI(t) // banco novo só deste teste, já migrado; memoryAPI(t) usa memória
	token := api.login("user") // cria um usuário com esse papel
	body := api.expect(http.StatusCreated, http.MethodPost, "/api/v1/order", token, `{}`)
	// api.request devolve o status sem conferir (requisições concorrentes); api.db é o *sql.DB
}
```

O `databaseAPI` usa `TEST_DATABASE_URL` (exemplo no `.env.example`); sem ela, o teste é pulado. SQL escrito à mão não roda em memória: teste com ele.

## Testar a regra de negócio (Node)

Os helpers ficam em `tests/`. Com banco, cada arquivo de teste ganha um espaço novo e já migrado, apagado no fim; precisa do banco no ar (`docker compose up -d --wait`):

```ts
import { test } from "node:test";
import { expect, request } from "./api.js"; // antes de qualquer import de src/
import { login } from "./login.js";

test("checkout", async () => {
  const token = await login("user"); // cria um usuário com esse papel
  const order = await expect(201, "POST", "/order", { token, body: {} });
  // request devolve { status, body } sem conferir; SQL direto: query, do arquivo database
});
```

## Desfazer

```sh
crudding remove crud product
crudding remove auth
```

Apaga os arquivos do comando e dos que ele executou, desfaz chaves JSON/dependências e re-renderiza os arquivos com `{{slot "..."}}` sem ele. Recusa se outro comando ainda depende dele, dizendo qual remover antes. Chaves JSON que você alterou e migrações ficam, com aviso. **Apaga também as edições feitas nos arquivos que o comando criou.**

Para mudar os campos de um model já editado, altere model, repository e uma migração nova à mão, em vez de remover e recriar.

## Inspecionar

```sh
crudding info --json       # stack, layout, comandos executados e rotas
crudding commands --json   # o que dá para adicionar
crudding stacks
```

## Mudar como uma peça é gerada, ou criar outra

```sh
crudding commands copy service    # copia a peça para .crudding/commands/, para editar
crudding commands pull <url> [nome] [--ref <tag>] [--path <pasta>]
crudding commands update [pacote] # sem nome, atualiza os pacotes oficiais
```

Os comandos oficiais vêm de repositórios remotos autocontidos por linguagem (`crudding-web-go`, `crudding-web-python`, `crudding-web-node`), baixados **sob demanda** para `~/.crudding/commands/` conforme a linguagem usada (configurável via `CRUDDING_COMMANDS_REPO_BASE`, `CRUDDING_COMMANDS_REPOS`, `CRUDDING_COMMANDS_REF` ou pasta local `CRUDDING_DEFAULT_COMMANDS_DIR`). A versão em `.crudding/commands/` do projeto e os pacotes do usuário têm prioridade sobre os oficiais, inclusive dentro do `crud`. Como escrever uma receita: [references/commands.md](references/commands.md).

Para transformar em comando algo que já existe no projeto, sem escrever a receita: `crudding commands create <comando> <exemplo> <arquivos>... [--register <arquivo>]` (ver [references/templates.md](references/templates.md)).

Em projetos que não nasceram do crudding: `crudding init l:<lang> f:<framework> a:<arch>`, ajuste `layout` no `project.crud` às pastas do projeto e defina templates com `{{slot "..."}}` em `.crudding/commands/` (ou gere comandos a partir de exemplos existentes com `crudding commands create ... --register`).

## Templates de projeto

```sh
crudding template list --json
crudding template use <template> <nome-do-projeto> [-- <comando> [args]]...
crudding add template <pasta> [nome]
```

Um template é um projeto inteiro guardado em `~/.crudding/templates/`. O que ele sabe acrescentar são os comandos dele: rode `crudding commands` no projeto criado. Para levar um projeto a outra versão do template (as versões são as tags do repositório git dele):

```sh
crudding update list --json                          # versões, a atual e a mais nova (--pack <pacote> para pacotes)
crudding update [<versão>] --dry-run --json          # sem versão, a mais nova; não grava nada
crudding update [<versão>] --json                    # com conflitos, falha e não grava nada
crudding update [<versão>] --force --json            # nas linhas mudadas dos dois lados, fica a do template
crudding update --pack <pacote> [<versão>] --json    # atualiza um pacote de comandos (crudding commands pull)
crudding update --all --json                         # atualiza o template e todos os pacotes registrados
crudding update rollback                             # desfaz o último update (template ou pacote)
```

Se o `--dry-run` trouxer `conflicts`, o projeto perde, com `--force`, as linhas que ele mudou nesses trechos (as que só acrescentou ficam): mostre-os ao usuário antes de usar e refaça depois o que ainda for preciso. Depois de um update, leia `warnings` (arquivos que saíram do template com o que o projeto acrescentou neles, comandos que não rodam na versão nova) e rode os testes. Detalhes: [references/templates.md](references/templates.md).

Exportar, importar, baixar do git e projetos de versões antigas (`add endpoint`, `template_endpoint`): [references/templates.md](references/templates.md).
