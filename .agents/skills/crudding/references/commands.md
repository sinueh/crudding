# Escrever um comando (`<comando>.crud`)

Um comando é uma receita JSON, `<comando>.crud`, mais a pasta `<comando>/` com os templates dela. Os embutidos usam este mesmo formato: `crudding commands copy <comando>` traz qualquer um para servir de exemplo ou ser adaptado. Se o comando só precisa copiar algo do projeto com outro nome, `crudding commands create` escreve a receita: ver [templates.md](templates.md).

A receita é procurada nesta ordem, e a primeira vale:

1. `.crudding/commands/` do projeto;
2. `~/.crudding/commands/<pacote>/` (os de `crudding commands pull`);
3. as embutidas.

Em cada lugar, uma receita em `<linguagem>/<comando>.crud` (`go/`, `python/`, `node/`) vale antes da que está na raiz. Nomes de comando usam letras minúsculas, números e hífens.

## Exemplo

```jsonc
// .crudding/commands/worker.crud
{
  "summary": "worker de fila",
  "args": [
    { "name": "name", "type": "name", "help": "nome do worker" },
    { "name": "queue", "default": "padrao", "help": "fila" }
  ],
  "requires": ["base"],
  "files": [{ "from": "worker.go.tmpl", "to": "internal/workers/{{.name}}.go" }],
  "inserts": [
    { "into": "{{.Layout.main}}", "marker": "// crudding:workers", "lines": ["go workers.Start{{.name.Pascal}}(\"{{.queue}}\")"] }
  ],
  "append": [{ "into": "go.mod", "lines": ["require github.com/hibiken/asynq v0.24.1"] }],
  "next": ["go mod tidy"]
}
```

```sh
crudding add worker send_mail queue:emails
crudding remove worker send_mail
```

Antes, ponha a linha `// crudding:workers` no `main`, onde as chamadas devem entrar: ela não existe nos projetos gerados.

(O arquivo de verdade é JSON puro, sem comentários. Campos desconhecidos são erro.)

## Campos da receita

| Campo | O que faz |
| :--- | :--- |
| `summary` | uma linha, para `crudding commands` |
| `languages` | só aparece nestas linguagens; vazio = todas |
| `args` | argumentos (abaixo) |
| `once` | `true`: só pode haver uma execução |
| `requires` | execuções que precisam existir (`"base"`, `"model {{.name}}"`) e que não poderão ser removidas antes desta |
| `conflicts` | execuções que não podem existir |
| `use` | outros comandos a executar antes: `{ "when", "command", "args": {...} }`. Pula os já executados com o mesmo nome. É assim que se compõem peças |
| `files` | arquivos novos: `{ "when", "from", "to", "raw", "keep" }`. `from` é relativo à pasta da receita; se for uma pasta, copia a árvore, renderizando só os `.tmpl`. `raw` copia sem renderizar. `keep` faz o `remove` deixar o arquivo |
| `packages` | pastas Python que precisam de `__init__.py` (e as de cima) |
| `inserts` | linhas logo acima de um marker, com a indentação dele: `{ "when", "into", "marker", "lines" ou "from", "unique", "create" }`. Sem `into`, procura o único arquivo do projeto com o marker. `unique` pula as linhas que já existem (imports). `create` é o conteúdo inicial se o arquivo não existir |
| `append` | acrescenta ao fim as linhas que faltam: `{ "when", "into", "lines" ou "from" }` (dependências) |
| `merge` | mescla num JSON, sem mexer no resto do arquivo: `{ "when", "into", "value" ou "from" }`. O `remove` tira as chaves acrescentadas; um valor que já existia e foi trocado não volta (a CLI avisa) |
| `vars` | dados publicados para os outros comandos, em `.Project` |
| `routes`, `next`, `warnings` | listas mostradas no resumo. `routes` também aparece em `crudding info` |
| `edit` | arquivos que a pessoa deve completar: `{ "path", "reason" }` |
| `outline` | arquivos (`.go`, `.py` e `.ts`) de que o `--json` mostra as assinaturas: o que o código da pessoa vai chamar |

### `args`

| Chave | Significado |
| :--- | :--- |
| `name` | nome do argumento |
| `type` | `string` (padrão); `name` (snake_case, obrigatório, no máximo um, identifica a execução); `flag` (`--protected`); `list` (separado por vírgula); `fields` (campos `nome:tipo`, exige um `name`) |
| `help`, `default`, `choices`, `required` | |
| `inherit` | usa o valor que outro comando recebeu para o mesmo nome: com `"inherit": "model"`, `service product` lê os campos de `model product`, e passa a depender dele (o `remove` de `model product` é recusado enquanto ele existir) |
| `refs` | em `fields`: cada `x:ref` exige que este comando já tenha sido executado para `x` |

Os obrigatórios podem ser posicionais, na ordem declarada. Os opcionais só pelo nome: `queue:emails` ou `--queue emails`.

## Templates

Todo texto da receita e os arquivos de `from` passam pelo `text/template` do Go. Usar uma chave que não existe é erro. Em `when`, vazio e `false` são falsos; nas listas, um texto que fica vazio é ignorado.

| Dado | Conteúdo |
| :--- | :--- |
| `{{.queue}}` | o argumento |
| `{{.name}}` | snake_case; e `.name.Snake`, `.Kebab`, `.Pascal`, `.Camel` |
| `{{.Project.X}}` | `Name`, `Slug`, `Language`, `Runtime`, `Framework`, `Architecture`, `Database`, `ORM`, `GoModule` (Go) e os `vars` dos comandos executados (o `base` publica `Run`, o comando que sobe o servidor) |
| `{{.Layout.x}}` | caminho da entrada `x` do `layout`; e `.Dir`, `.Package` (Go), `.Module` (Python), `.Sibling "x"` (o arquivo `x` na mesma pasta, com a mesma extensão). `{{.Layout.Has "x"}}` diz se existe |
| `{{.Migration}}` | número da próxima migração |
| `{{.fields}}` | num argumento `fields`: `.List` (cada campo com `.Name`, `.Column`, `.Kind`, `.Type`, `.Decl`, `.InDecl`, `.PatchDecl`, `.OutDecl`, `.Nullable`...), `.Owner`, `.Store` (`sql` ou `memory`), `.Dialect`, `.SQL`, `.CreateTable`, `.DropTable`, `.ModelImports`, `.SamplePayload` |

Funções: `replace`, `quoted` (lista como `"a", "b"`), `dict`, `installed "db"` (nomes com que um comando já rodou), `exists "caminho"` (se um arquivo do projeto existe), `glob "migrations/*.sql"` (os arquivos do projeto que casam, em ordem), `include "partial" .`, `fail "mensagem"` (recusa a execução), em Go `imports` e `pkg`, e em Node `importPath .Layout.service .Layout.model` (o caminho do import, visto do primeiro arquivo). Arquivos `_partials/*.tmpl` ao lado das receitas guardam `{{define}}` comuns.

Arquivos `.go` gerados passam pelo gofmt.

## `layout` e markers

Prefira `{{.Layout.main}}` a um caminho fixo: a receita passa a servir para qualquer arquitetura. O projeto pode ter entradas próprias: acrescente `"worker": "internal/workers/{{.name}}.go"` ao `layout` do `project.crud` e use `{{.Layout.worker}}`.

Chaves dos projetos gerados: `main`, `config`, `auth`, `model`, `repository`, `service`, `handler`, `test`; em Go também `routes` e `types`; em `hexagonal` e `clean_arch`, `repository_port` (e `service_port` em Go). Em Node também `routes`, `env`, `http` (tipos e erros HTTP), `server`, `database`, `mongo` e `tests`.

| Marker (`//` em Go e Node, `#` nos demais) | Onde |
| :--- | :--- |
| `crudding:imports`, `crudding:routes` | `routes` em Go e Node, `main` em Python |
| `crudding:middlewares` | `routes`, em Go |
| `crudding:db-struct`, `db-load` (Go); `db-config` (Python) | `config`; a conexão fica num arquivo ao lado, com o nome do banco |
| `crudding:db-init` | `main`, em Go e Node (que também tem `db-imports` ali) |
| `crudding:test-database` | `tests/api`, em Node |
| `crudding:compose-services`, `crudding:compose-volumes` | `docker-compose.yml` |
| `crudding:env` | `.env.example` |

Crie os seus à vontade: um marker é só uma linha de comentário única no arquivo.

## Garantias

- Tudo é validado antes de gravar e nada é sobrescrito. Se algo falhar, inclusive no meio de um lote com `--`, o projeto volta ao que era.
- Os caminhos precisam ficar dentro do projeto e fora do `project.crud` e de `.crudding/lock.json`, `commands/` e `updates/`. Symlinks não saem da pasta das receitas.
- O que cada comando criou fica anotado em `.crudding/lock.json`, sem cópia do código, e o `remove` usa só isso: funciona mesmo que a receita tenha mudado ou sido apagada. Se o arquivo se perder, é refeito pelas receitas.
- Se um `when` ou um template depende de outro comando (`installed`, `.Project.Database`), declare esse comando em `requires`: assim ele não sai antes.
- Uma linha avulsa (`unique`, `append`) ou uma chave de `merge` usada por dois comandos só sai com o último, e a que já era sua fica. Um bloco que você alterou também fica, com aviso.

## Compartilhar

Um repositório git com as receitas na raiz, numa subpasta (`--path`) ou em `.crudding/commands/`:

```sh
crudding commands pull <url> [nome] [--ref <branch|tag>] [--path <subpasta>]
crudding commands update <nome>
```

As receitas não gravam fora do projeto, mas geram código que será executado: só baixe de quem você confia.
