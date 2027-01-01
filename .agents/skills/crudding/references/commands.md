# Escrever um comando (`<comando>.crud`)

Um comando é uma receita JSON, `<comando>.crud`, mais a pasta `<comando>/` com os templates dela. Os comandos oficiais usam este mesmo formato: `crudding commands copy <comando>` traz qualquer um para servir de exemplo ou ser adaptado. Se o comando só precisa copiar algo do projeto com outro nome, `crudding commands create` escreve a receita: ver [templates.md](templates.md).

A receita é procurada nesta ordem, e a primeira vale:

1. `.crudding/commands/` do projeto;
2. `~/.crudding/commands/<pacote>/` (os de `crudding commands pull`);
3. `~/.crudding/commands/crudding-<lang>/` (pacote oficial autocontido da linguagem, com `stack.json` e todas as receitas na raiz), baixado sob demanda.

Um pacote pode ser de linguagem única (com `stack.json` na raiz — todas as receitas e `_partials/` na raiz valem só para aquela linguagem) ou multi-linguagem (`<linguagem>/<comando>.crud` vale antes de `<comando>.crud` na raiz). Pacotes remotos também podem adicionar ou sobrescrever stacks (`stack.json`) usadas em `crudding new` e `crudding stacks`. Nomes de comando usam letras minúsculas, números e hífens.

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
  "slots": {
    "workers": { "lines": ["go workers.Start{{.name.Pascal}}(\"{{.queue}}\")"] }
  },
  "append": [{ "into": "go.mod", "lines": ["require github.com/hibiken/asynq v0.24.1"] }],
  "next": ["go mod tidy"]
}
```

```sh
crudding add worker send_mail queue:emails
crudding remove worker send_mail
```

Antes, copie o `base` (`crudding commands copy base`) e ponha `{{slot "workers"}}` em `.crudding/commands/base/main.go.tmpl`, onde as chamadas devem entrar (ou declare em `files` um template com `"existing": true` para um arquivo que já existe no projeto).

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
| `files` | arquivos gerados ou gerenciados: `{ "when", "from", "to", "raw", "keep", "shared", "existing" }`. `from` é relativo à pasta da receita; se for uma pasta, copia a árvore, renderizando só os `.tmpl`. `raw` copia sem renderizar. `keep` faz o `remove` deixar o arquivo (migrações). `shared` cria o arquivo na primeira execução que o usa e o apaga quando a última sai (`docker-compose.yml`, `.env.example`). `existing` re-renderiza os `{{slot "..."}}` de um arquivo que já existia no projeto, sem criá-lo nem apagá-lo |
| `packages` | pastas Python que precisam de `__init__.py` (e as de cima) |
| `slots` | linhas entregues a um `{{slot "<nome>"}}` declarado num `.tmpl` ativo, herdando a indentação da linha do slot: `{ "<nome>": { "when", "lines" ou "from", "unique" } }`. Slots vazios somem sem deixar linha em branco. `unique` evita repetir linhas iguais entregues por vários comandos (imports) |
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
| `{{.Project.X}}` | `Name`, `Slug`, `Snake`, `Pascal`, `Camel`, `Language`, `Runtime`, `Framework`, `Architecture`, `Database`, `ORM`, `GoModule` (Go) e os `vars` dos comandos executados (o `base` publica `Run`, o comando que sobe o servidor) |
| `{{.Layout.x}}` | caminho da entrada `x` do `layout`; e `.Dir`, `.Base` (`Product.java`), `.Stem` (`Product`), `.Package` (Go), `.Module` (Python), `.Sibling "x"` (o arquivo `x` na mesma pasta, com a mesma extensão). `{{.Layout.Has "x"}}` diz se existe |
| `{{.Migration}}` | número da próxima migração (`000001`, `000002`...), contado pelos arquivos `NNNNNN_*.sql` ou `VNNNNNN__*.sql` na pasta `migrations_dir` do `stack.json` (ou `layout.migrations` no `project.crud`; padrão `migrations/`) |
| `{{.fields}}` | num argumento `fields` (funciona em qualquer linguagem, com mapeamento opcional via `"fields"` no `stack.json`): `.List` (cada campo com `.Name` — que aplica `field_case` e `initialisms` do `stack.json` —, `.Snake`, `.Kebab`, `.Pascal`, `.Camel`, `.Column`, `.Kind`, `.Type`, `.RefTable`, `.Sample` e `.Update` em **JSON** — ex.: `"sample name"`, `true`, `false`, `9.99`; em Python converta `true`/`false` para `True`/`False` —, `.Decl`, `.InDecl`, `.PatchDecl`, `.OutDecl`, `.Nullable`, `.Required`, `.Min`, `.MaxLen`, `.Low`, `.High`, `.Digits`, `.Scale`, `.Step`, `.Unique`...), `.Owner`, `.Store` (`sql` ou `memory`), `.Dialect`, `.SQL` (com `.Select`, `.SelectOne`, `.Insert`, `.Update`, `.Delete` já formatados como **literal de string** com aspas/crases conforme `string_literal` — use `{{.fields.SQL.Insert}}` sem aspas extras), `.CreateTable`, `.DropTable`, `.SamplePayload`, `.UpdatePayload`, `.SampleValues`, `.UpdateValues`. **Atenção:** `.Store` só vira `"sql"` (preenchendo `.Dialect`, `.SQL`, `.CreateTable` e `.DropTable`) quando algum comando anterior publicou `"vars": { "Database": "postgres" }` ou `"mysql"`; sem isso, `.CreateTable` e `.DropTable` ficam vazios |

Funções: `slot "nome"` (declara um ponto de encaixe preenchido por `slots` de outros comandos), `snake`, `kebab`, `pascal`, `camel`, `upper`, `lower`, `replace`, `split`, `join`, `hasPrefix`, `hasSuffix`, `contains`, `trimPrefix`, `trimSuffix`, `trimSpace`, `default` (`default "Object" valor`), `json`, `quoted` (lista como `"a", "b"`), `dict`, `installed "db"` (nomes com que um comando já rodou), `exists "caminho"` (se um arquivo do projeto existe), `glob "migrations/*.sql"` (os arquivos do projeto que casam, em ordem), `include "partial" .`, `fail "mensagem"` (recusa a execução), em Go `imports` e `pkg`, e em Node `importPath .Layout.service .Layout.model` (o caminho do import, visto do primeiro arquivo). Arquivos `_partials/*.tmpl` ao lado das receitas guardam `{{define}}` comuns.

### `stack.json` (linguagens e campos tipados declarativos)

Para configurar tipos, `field_case` (`snake`, `camel`, `pascal`), `initialisms`, palavras reservadas (`keywords`, `reserved_fields`, `clashes`), placeholders SQL (`placeholder`), estilo de string literal (`string_literal`: `double`, `single`, `backtick`, `auto`) e `date_as_text` de qualquer linguagem sem alterar o binário, crie `.crudding/commands/stack.json` no projeto (ou `stack.json` na raiz de um pacote de linguagem única, ou `<lang>/stack.json` num pacote multi-linguagem).

- A chave raiz que identifica a linguagem é **`"name"`** (não `"language"`). Campos desconhecidos ou JSON inválido são recusados com erro.
- Campos opcionais no topo do `stack.json`: `"databases"` (bancos sugeridos no `new`), `"migrations_dir"` (pasta de migrações usada por `{{.Migration}}`, `update` e `rollback`, padrão `"migrations"`), `"lockfiles"` (mapa `"arquivo": "comando"`, ex.: `{"blood.lock": "blood lock"}`), `"ignore"` (pastas/padrões ignorados ao salvar/usar templates, ex.: `["target"]`) e `"reserved_names"` (nomes de template que disparam aviso ao renomear).
- `initialisms` é um objeto `{"id": "ID", "url": "URL"}` (aplicado em `{{.Name}}`, não em `{{.Pascal}}`).
- `placeholder` é um objeto por dialeto (`{"postgres": "$%d", "mysql": "?", "default": "?"}`).
- Uma receita precisa ter pelo menos uma ação (`use`, `files`, `slots`, `append` ou `merge`; uma receita só com `vars` é recusada). Argumentos com `default` (não `required`) só são passados como `chave:valor` ou `--chave valor`. Receitas pensadas para funcionar também em projetos criados com `crudding init` (que não executam `base`) não devem declarar `"requires": ["base"]`.

```json
{
  "name": "java",
  "label": "Java",
  "frameworks": ["spring"],
  "runtimes": [],
  "orms": [],
  "layouts": {
    "layered": {
      "entity": "src/main/java/com/example/{{.Project.Snake}}/entity/{{.name.Pascal}}.java"
    }
  },
  "fields": {
    "types": {
      "str": "String",
      "text": "String",
      "int": "Integer",
      "float": "Double",
      "decimal": "BigDecimal",
      "bool": "Boolean",
      "date": "LocalDate",
      "datetime": "Instant",
      "uuid": "UUID",
      "ref": "Long"
    },
    "user_type": "UUID",
    "field_case": "camel",
    "initialisms": { "id": "ID", "url": "URL" },
    "keywords": ["class", "package", "interface"],
    "reserved_fields": ["serial_*"],
    "clashes": ["object"],
    "placeholder": { "default": "?" },
    "string_literal": "double",
    "date_as_text": false
  }
}
```

Arquivos `.go` gerados passam pelo gofmt.

## `layout` e slots

Prefira `{{.Layout.main}}` a um caminho fixo: a receita passa a servir para qualquer arquitetura. O projeto pode ter entradas próprias: acrescente `"worker": "internal/workers/{{.name}}.go"` ao `layout` do `project.crud` e use `{{.Layout.worker}}`.

Chaves dos projetos gerados: `main`, `config`, `auth`, `model`, `repository`, `service`, `handler`, `test`; em Go também `routes` e `types`; em `hexagonal` e `clean_arch`, `repository_port` (e `service_port` em Go). Em Node também `routes`, `env`, `http` (tipos e erros HTTP), `server`, `database`, `mongo` e `tests`.

| Slot (`{{slot "<nome>"}}` nos `.tmpl`) | Onde é declarado |
| :--- | :--- |
| `imports`, `routes` | `routes` em Go e Node, `main` em Python (`base`) |
| `middlewares` | `routes`, em Go (`base`) |
| `db-struct`, `db-load` (Go); `db-config` (Python) | `config` (`base`); a conexão fica num arquivo ao lado, com o nome do banco |
| `db-init` | `main`, em Go e Node (`base`, que em Node também tem `db-imports`) |
| `test-database` | `tests/api`, em Node (`test-base`) |
| `compose-services`, `compose-volumes` | `docker-compose.yml` (`compose`, `shared: true`) |
| `env` | `.env.example` (`compose`, `auth`, `test-db`, `shared: true`) |

Crie os seus à vontade: basta pôr `{{slot "meu-slot"}}` num `.tmpl` de `files` e entregar linhas em `"slots": { "meu-slot": ... }`. Nenhum comentário de marcação vai para o código gerado.

## Garantias

- Tudo é validado antes de gravar (incluindo se todo slot preenchido existe em algum template ativo) e nenhum arquivo novo sobrescreve um existente. Se algo falhar, inclusive no meio de um lote com `--`, o projeto volta ao que era.
- Os caminhos precisam ficar dentro do projeto e fora do `project.crud` e de `.crudding/lock.json`, `commands/` e `updates/`. Symlinks não saem da pasta das receitas.
- O que cada comando criou fica anotado em `.crudding/lock.json`, sem cópia do código. Arquivos com `{{slot "..."}}` são re-renderizados a partir de seus `.tmpl` a cada `add`/`remove`; se a receita for apagada, o `remove` ainda desfaz as linhas pelo código registrado no lock. Se o lock se perder, é refeito pelas receitas.
- Se um `when` ou um template depende de outro comando (`installed`, `.Project.Database`), declare esse comando em `requires`: assim ele não sai antes.
- Uma linha avulsa (`unique`, `append`) ou uma chave de `merge` usada por dois comandos só sai com o último, e a que já era sua fica.

## Compartilhar

Um repositório git com as receitas na raiz, numa subpasta (`--path`) ou em `.crudding/commands/`:

```sh
crudding commands pull <url> [nome] [--ref <branch|tag>] [--path <subpasta>]
crudding commands update [nome]    # sem nome, atualiza os pacotes oficiais instalados (ou os da linguagem do projeto)
```

Os repositórios padrão (`https://github.com/crudding/crudding-web-go.git`, `crudding-web-python.git`, `crudding-web-node.git`) podem ser configurados por variáveis de ambiente: `CRUDDING_COMMANDS_REPO_BASE` (prefixo base, ou `off` para desabilitar o download automático), `CRUDDING_COMMANDS_REPOS` (JSON mapeando linguagem/pacote para URL ou `{"url","ref","path"}`), `CRUDDING_COMMANDS_REF` ou `CRUDDING_DEFAULT_COMMANDS_DIR` (pasta local no formato `commands/`, sem git, para desenvolvimento e uso offline).

As receitas não gravam fora do projeto, mas geram código que será executado: só baixe de quem você confia.
