# AGENTS.md

Instruções para agentes de IA que **desenvolvem o crudding** (este repositório).

O guia de **uso** da CLI fica na skill [`.agents/skills/crudding/SKILL.md`](.agents/skills/crudding/SKILL.md), com detalhes em `references/`. Esses arquivos são embutidos no binário (`crudding.Skill` em `assets.go`) e instalados em outros projetos por `crudding skill`. Ao mudar o comportamento de um comando ou o formato das receitas, atualize a skill junto: ela é a documentação que os agentes dos usuários leem.

---

## 1. Visão geral

**crudding** é uma CLI em **Go 1.27** que monta APIs por peças.

**O objetivo é tirar o boilerplate do caminho**: configuração, banco, migrações, rotas, autenticação, validação básica e base de testes saem prontos e seguros, para quem usa (pessoa ou agente) escrever só regra de negócio. Isso decide o que entra nas receitas:

- se todo projeto escreveria igual, é boilerplate: gere, e de um jeito que ninguém precise corrigir depois;
- se depende do domínio (fechar um carrinho, calcular um total), é regra de negócio: não gere.

Há **um motor só**, `internal/command`: ele executa receitas (`<comando>.crud` mais uma pasta de templates). Todo código gerado sai de uma receita. O catálogo oficial fica dividido em repositórios git remotos autocontidos por linguagem (`crudding-web-go`, `crudding-web-python`, `crudding-web-node`, com `stack.json` e todas as receitas direto na raiz), baixados sob demanda em `~/.crudding/commands/` conforme a linguagem usada — e usa exatamente o mesmo formato das receitas em `.crudding/commands/`. A pasta `commands/` permanece neste repositório (sem `go:embed`) como fonte para testes locais (via `CRUDDING_DEFAULT_COMMANDS_DIR`) e extração para os repositórios remotos.

Daí a regra principal: **não escreva código Go para gerar uma funcionalidade**. Escreva ou altere uma receita. Se a receita não consegue expressar algo, estenda o formato de um jeito que sirva a qualquer comando. O motor não conhece nomes como `auth`, `db` ou `crud`; a exceção é o `base`, que o `new` executa primeiro.

Cada comando faz uma coisa. O que é grande se compõe com `use`: `crud` só executa `model`, `migration`, `repository`, `service`, `handler` e `test`; `db` executa `compose`; `auth` executa `auth-migration`.

---

## 2. Estrutura

```text
commands/                    # catálogo oficial (fonte do repo remoto e testes locais; não embutido no binário)
├── *.crud, <comando>/       # valem para várias linguagens: compose, migration, auth-migration, crud
├── _partials/*.tmpl         # {{define}} comuns
└── go/ python/ node/
    ├── stack.json           # frameworks, runtimes, ORMs e o layout de cada arquitetura
    ├── _partials/
    └── *.crud, <comando>/   # base, db, auth, model, repository, service, handler, test
cmd/crudding/                # entrada; delega para internal/cli
cmd/genall/                  # gera todas as stacks: genall -out DIR -lang go -- db postgres -- crud ...
internal/cli/                # linha de comando
├── cli.go                   # verbos fixos (new, init, add, remove, commands, template, update, info, stacks, skill) e a ajuda
├── new.go                   # new e o menu interativo
├── commands.go              # commands list|copy|create|pull|update
├── template.go              # add template, template list|use|export|import|pull|update
├── update.go                # update, update list|rollback
├── info.go                  # info, stacks, skill
├── steps.go                 # separa os comandos em "--"
└── summary.go               # resumo em texto e --json
internal/command/            # o motor
├── recipe.go                # formato da receita e validação
├── args.go                  # argumentos, herança e ajuda gerada da receita
├── data.go                  # dados e funções dos templates, checkPath
├── fields.go                # campos tipados -> views dos templates (configurável por stack.json)
├── gofmt.go                 # go.mod e gofmt para arquivos .go
├── merge.go                 # merge em JSON que preserva o arquivo e pode ser desfeito
├── catalog.go               # onde as receitas são procuradas, copy e as stacks
├── add.go                   # execução: receita -> patch -> registro
├── slots.go                 # expansão e sincronização de templates com {{slot "..."}}
├── outline.go               # assinaturas do código gerado, para o --json
├── remove.go                # desfaz uma execução
├── resolve.go               # project.crud + lock -> o que cada comando fez (Load)
├── new.go                   # new e init
├── example.go               # commands create: um exemplo do projeto vira receita
├── upgrade.go               # project.crud da versão 1 -> atual
└── pack.go                  # pacotes de comandos baixados do git
internal/template/           # projetos guardados como modelo: copiar, renomear, zip
├── update.go                # leva um projeto a outra versão do template, e o rollback
└── merge.go                 # merge de três vias dos arquivos e do project.crud
internal/remote/             # git clone e .remotes.json, para pacotes e templates; repo.go: versões (tags)
internal/patch/              # aplica mudanças num projeto, com Journal para o rollback
internal/fields/             # leitura dos campos e SQL por dialeto
internal/manifest/           # o registro do projeto
├── manifest.go              # Manifest e Run, como ficam na memória
├── lock.go                  # formato do .crudding/lock.json
└── store.go                 # em disco: project.crud e .crudding/lock.json
internal/project/            # nome e slug do projeto
internal/tui/                # menu Bubble Tea
internal/test/               # testes
```

---

## 3. Como funciona

### Catálogo

`OpenCatalog(root)` / `OpenCatalogFor(root, lang)` juntam as origens nesta prioridade: `.crudding/commands/` do projeto, pacotes do usuário em `~/.crudding/commands/<pacote>/` (ou `CRUDDING_COMMANDS_DIR`, exceto os oficiais) e o(s) pacote(s) oficial(is) autocontido(s) por linguagem (`~/.crudding/commands/crudding-<lang>/`, com `stack.json` e receitas na raiz). O download é sob demanda por linguagem (usar Go baixa só `crudding-go`, sem baixar Python nem Node); configurável por `CRUDDING_COMMANDS_REPO_BASE` (padrão `https://github.com/crudding/crudding-web`, ou `off`), `CRUDDING_COMMANDS_REPOS` (mapa JSON por linguagem/pacote), `CRUDDING_COMMANDS_REF` ou pasta local `CRUDDING_DEFAULT_COMMANDS_DIR`. Pacotes com `stack.json` na raiz têm escopo restrito àquela linguagem (`source.language`); pacotes multi-linguagem resolvem `<linguagem>/<comando>.crud` antes de `<comando>.crud`. Uma receita de prioridade maior substitui a de mesmo nome inclusive quando outra a executa por `use`. Os arquivos `stack.json` (raiz ou `*/stack.json`) são carregados dinamicamente na mesma ordem de prioridade (`Catalog.Stacks()`), permitindo que pacotes remotos definam ou sobrescrevam stacks. Pacotes oficiais vindos do git (`.remotes.json`) são registrados em `packs` no `project.crud`, habilitando `crudding update --pack crudding-<lang>` / `--all`. As pastas em disco são lidas por um `os.Root`.

### `add`

1. `cli.ParseSteps` separa os comandos em `--`; `command.Add` executa o lote numa `session` com um `patch.Journal` só. Qualquer erro faz `Rollback` de tudo, inclusive do `project.crud` e do `.crudding/lock.json`.
2. Para cada passo (`session.run`): lê os argumentos (`parseArgs`), aplica herança, padrões e validação (`complete`), confere `once` e `conflicts`, executa `use`, confere `requires` e só então monta o patch (`build`).
3. `patch.Apply` valida o patch inteiro antes de gravar (arquivo novo não pode existir), e `session.syncSlots` re-renderiza os arquivos cujos templates usam `{{slot "..."}}` com as entregas (`slots`) de todos os comandos ativos (sem deixar comentários de marcação no código gerado).
4. O que foi feito vira um `manifest.Run`: a linha que o usuário digitou vai para o `project.crud`, e o que ela criou, para o `.crudding/lock.json`.

### `remove`

Desfaz os arquivos criados e também os `uses`, na ordem inversa, menos os que outra execução também usa (ex.: `test-base`), re-renderiza os templates com `{{slot "..."}}` sem o comando removido, e recusa se outra execução tem em `requires` algo que sairia. Três tipos de registro têm regra própria:

- linhas `avulsa` (`append` e `slots` com `unique: true`: imports, dependências) e `merges` (chaves acrescentadas a um JSON, como as dependências do `package.json`) podem ter mais de um dono e só saem com o último. O que já era do usuário nunca é anotado;
- `shared` (`docker-compose.yml`, `.env.example` via `files[].shared`, e `__init__.py` via `packages`) só é apagado quando ninguém mais usa (e, para `__init__.py`, quando continua vazio);
- `kept` (migrações) e `merged` (JSON em que um valor existente foi trocado) ficam, com aviso.

### `project.crud`

`version: 3`. Guarda só o que uma pessoa lê e edita: a stack, o `layout` (onde cada peça grava, copiado do `stack.json` e editável), `ignore` (o que não vai para um template), `template` e, em `commands`, a lista do que o usuário executou.

### `.crudding/lock.json`

Diz, para cada comando, a lista do que ele criou (`lock.go`):

```json
{
  "crud product": [
    {"usa": ["model product", "service product", "handler product"]}
  ],
  "handler product": [
    "internal/handlers/product.go",
    {"internal/routes/routes.go": "8 linhas 4a41fcc7"}
  ]
}
```

Um texto é um arquivo criado. Das linhas entregues por `slots` ou `append` só fica um código curto (`patch.Mark`, que ignora espaço em branco): **não grave cópias de código**. `avulsa` é uma linha individual (`append` ou slot `unique`); `mantido`, `compartilhado` e `trocado` são `kept`, `shared` e `merged`; um objeto são os valores de um `merge`. A ordem é fixa, com um item por linha, e num conflito do git valem as linhas dos dois lados.

`command.Load` (`resolve.go`) junta os dois arquivos: executa as linhas do `project.crud` de novo, na ordem, numa `session` com `replay` (sem gravar nada), para ter os argumentos e as `vars`, e troca o que a receita faria hoje pelo que está no lock. `manifest.Read` só dá as linhas. Casos especiais:

- a receita sumiu ou falha: o `Run` fica com `Err` e sai do lock, e o `remove` dele funciona;
- o lock não tem o comando (foi apagado): vale o que a receita diz, e a próxima gravação o refaz. O número da migração vira um padrão, e o arquivo é achado no disco;
- as duas coisas: `Lost`, e o `remove` dele é recusado.

Ao copiar um projeto para um template ou de um template, `renameRuns` refaz os códigos com as linhas já renomeadas. O nome do comando nunca é trocado, só o que vem depois dele, e os caminhos em `.crudding/commands/` também não: são nomes de receitas.

A versão 2 trazia o registro de cada execução no `project.crud`, e por pouco tempo ele ficou em `.crudding/runs/`. As duas são lidas (`Legacy`), usadas como estão no primeiro comando e convertidas na primeira gravação. A versão 1 é recusada, com a indicação de rodar `crudding init`. `service product` conhece os campos de `model product` porque um comando herda os argumentos de outro (`inherit`).

### Templates

Um template é só uma pasta copiada com o nome trocado, só em palavras inteiras (`internal/template`, `renamer`); ele não gera código. O que os projetos dele sabem acrescentar são receitas em `.crudding/commands/`, executadas pelo mesmo motor. **Não crie outro mecanismo de geração para templates.**

`crudding update` (`template.UpdateProject`) compara duas versões do template: gera o projeto em cada uma, com o mesmo `copyProject` do `pull` e do `use`, e leva a diferença ao projeto com `git merge-file`. Nas duas, `generate` executa de novo as linhas do `project.crud` que o template não tinha na versão de origem (`replay`), para o código dos comandos do projeto acompanhar receitas, framework e arquitetura novos; as migrações deles (`Kept`) ficam de fora, e uma linha que falha numa das versões sai das duas (`generateBoth`). Um trecho mudado nos dois lados só é conflito quando os dois mudaram as mesmas linhas (`hunk.resolve`): linhas que um lado só acrescentou ficam, as que os dois acrescentaram no mesmo ponto, ou separadas só por linhas em branco, ficam todas (com o aviso de `addedTogether`), as que um lado inseriu entre linhas que o outro trocou uma por uma vão para o mesmo lugar (`hunk.interleave`), e mudanças em linhas diferentes, mesmo vizinhas, ficam todas (`hunk.separate`). Arquivos `.json` são juntados chave por chave (`command.MergeJSON`), e um arquivo que saiu do template e se parece com um que entrou (sem contar o boilerplate, linhas que outros arquivos fora de `.crudding/commands/` também têm) é um renome (`renames`), que leva as mudanças do projeto, e o registro e o `layout` passam para o caminho novo (`renamePaths`); um caminho que o registro ainda cita, mas que o template renomeou à mão sem mudar o lock dele, também (`staleRenames`). Os arquivos dos comandos que o projeto removeu não voltam, nem os que a versão nova da receita deles cria (`droppedFiles`). O fim de linha `\r\n` não conta como mudança, lockfiles (`lockfiles`) ficam como no projeto e as migrações novas do template são renumeradas depois das do projeto (`renumberMigrations`, que mantém junto o par up/down) e, nos updates seguintes, reconhecidas pelo nome sem o número (`alignMigrations`); as que o projeto já tem nunca mudam nem saem, nem com `--force` (`keepMigrations`): só a mudada dos dois lados é conflito, porque o código iria para o do template e a tabela não. Num conflito, sem `--force`, nada é gravado (`ErrConflicts`); com ele, vale o do template nas linhas que os dois mudaram, e as que o projeto só acrescentou continuam (`hunk.force`, que não conta espaços: colunas realinhadas não são mudança). A ordem dos comandos no `project.crud` é a do projeto (`inProjectOrder`). O `project.crud` é juntado campo a campo (`mergeManifest`), não como texto. O que mudou fica num `snapshot` em `.crudding/updates/`, e o rollback é o mesmo merge ao contrário: sem mudanças posteriores, devolve tudo byte a byte, e avisa das migrações que apaga. A URL gravada no `project.crud` passa por `Remote.Public`, que tira as credenciais.

`command.CreateFromExample` escreve uma receita a partir de arquivos que já existem: troca o nome do exemplo por `{{.name}}` em todas as formas, gera templates `existing: true` com `{{slot "..."}}` para os arquivos de `--register` e registra o exemplo como um `Run`. `command.Upgrade` usa isso para converter o `template_endpoint` da versão 1. Os templates dos usuários podem ser da versão 1: `template.Use` converte a cópia e nunca altera o que está salvo.

---

## 4. Desenvolvimento

```sh
CRUDDING_DEFAULT_COMMANDS_DIR=./commands go run ./cmd/crudding new n:x l:go f:gin a:flat -- crud product name:str
go vet ./... && go test ./...
make genall          # todas as stacks em ./generated (usa CRUDDING_DEFAULT_COMMANDS_DIR=./commands)
make install
```

Os testes de `internal/test/` não compilam os projetos gerados (precisariam de rede e de várias linguagens). `TestMain` aponta `CRUDDING_DEFAULT_COMMANDS_DIR` para `./commands` para manter os testes rápidos e offline. Ao mexer em `commands/`, gere as stacks afetadas com o `genall` e compile ou teste cada uma, com e sem banco:

```sh
CRUDDING_DEFAULT_COMMANDS_DIR=./commands go run ./cmd/genall -out /tmp/x -lang go -- db postgres -- auth -- crud product name:str price:decimal
for p in /tmp/x/*/; do (cd $p && go mod tidy && go vet ./... && go test ./...); done
```

Em sandbox Flatpak, com o `go` só no host: `flatpak-spawn --host sh -c 'cd /caminho && go test ./...'`.

---

## 5. Diretrizes

1. **Sem dependências novas** sem necessidade: a única externa é `bubbletea`.
2. **Todo comando embutido precisa ser desfeito por inteiro.** `TestBuiltinCommandsRoundTrip` adiciona e remove tudo em todas as stacks e compara byte a byte.
3. **Peças soltas precisam funcionar sozinhas.** Declare em `requires` o que falta para o código compilar e tudo de que um `when` depende, e use `inherit` em vez de repetir argumentos. `TestPiecesEqualCrud` garante que rodar as peças uma a uma dá o mesmo que o `crud`.
4. **Código grande vai num arquivo novo, não num slot.** Use `slots` só para as linhas que ligam o arquivo novo ao resto (`imports`, `routes`, `db-init`, `env`...). `{{.Layout.config.Sibling "postgres"}}` dá um arquivo ao lado de outro.
5. **Use `{{.Layout.x}}`, não caminhos fixos**, para a receita servir a todas as arquiteturas. Diferenças de framework ficam em templates separados ou em `when`.
6. **Não relaxe a segurança dos caminhos.** Receitas e `project.crud` podem vir de terceiros: todo caminho passa por `checkPath` (dentro do projeto, fora do `project.crud`, de `.crudding/lock.json`, `commands/` e `updates/`), leituras passam por `os.Root`, o `git clone` recusa `ext::` e argumentos começando por `-`, e templates e `.zip` com symlinks ou caminhos para fora são recusados.
7. **Nada é sobrescrito**, e todo efeito em disco durante um `add` ou `remove` passa pelo `Journal`.
8. Erros com `fmt.Errorf("...: %w", err)`, dizendo o que fazer em seguida.

### Como acrescentar

- **Um comando**: `commands/[<linguagem>/]<comando>.crud` e a pasta de templates. Nenhum código Go. Atualize a tabela da skill e do README.
- **Uma arquitetura**: uma entrada em `layouts` do `stack.json`. Se alguma peça precisa de um arquivo a mais nela, crie uma chave nova e um `files` com `when: {{.Layout.Has "x"}}`.
- **Um framework**: o nome em `frameworks` do `stack.json` e os templates dele em `base`, `handler`, `auth` e `test`.
- **Uma linguagem**: `commands/<linguagem>/` (ou um pacote remoto) com `stack.json` e `base.crud`. Campos tipados (`type: "fields"`) funcionam para qualquer linguagem sem alterar o binário via `fieldProfile` (`internal/command/fields.go`) e a seção opcional `"fields"` no `stack.json` (`types`, `user_type`, `field_case`, `initialisms`, `keywords`, `reserved_fields`, `clashes`, `placeholder`, `string_literal`, `date_as_text`). `crudding init` também aceita qualquer linguagem livre.

### Node

Node é só TypeScript: o `runtime` do `stack.json` tem só `ts`, que o `new` escolhe sozinho, e um projeto em `js` é recusado. Um template serve a todos os frameworks: controllers recebem `{ params, query, headers, body, user }` e devolvem `{ status, body }`, e só `base/servers/<framework>.tmpl` conhece o framework. Não ponha código de framework nas outras peças. Os caminhos dos imports saem de `importPath`.

Para validar, gere as stacks com o `genall` e, em cada uma, rode `npm install && npm test && npm run typecheck`, sem banco, com postgres e com mysql: os drivers devolvem tipos diferentes.
