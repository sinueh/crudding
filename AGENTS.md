# AGENTS.md

Instruções para agentes de IA que **desenvolvem o crudding** (este repositório).

O guia de **uso** da CLI (comandos, flags, tipos de campo, regras para quem gera projetos) fica na skill [`.agents/skills/crudding/SKILL.md`](.agents/skills/crudding/SKILL.md), com detalhes em `references/`. Esses arquivos são embutidos no binário (`crudding.Skill` em `assets.go`) e instalados em outros projetos por `crudding add skill`. Ao mudar o comportamento de um comando, atualize a skill junto: ela é a documentação que os agentes dos usuários leem.

---

## 1. Visão Geral do Projeto

**crudding** é uma ferramenta de linha de comando (CLI) interativa desenvolvida em **Go 1.27** usando **Bubble Tea** (`github.com/charmbracelet/bubbletea`). Seu objetivo é fazer o scaffolding de novos projetos em diferentes linguagens, frameworks e padrões arquiteturais a partir de templates pré-definidos embutidos diretamente no binário (`embed.FS`).

### Capacidades Suportadas
- **Linguagens**:
  - `python`: frameworks `raw`, `fastapi`, `django`, `flask`.
  - `go`: frameworks `raw`, `gin`, `fiber`, `chi`.
  - `node`: runtimes `js` e `ts`; frameworks `raw`, `express`, `nest`, `fastify`.
- **Arquiteturas (Padrões de Pastas)**:
  - **Para Golang**:
    1. `flat`: tudo na raiz no pacote `main` (`template_model.go`, `template_types.go`, `template_service.go`, `template_handler.go`, `routes.go`, `main.go`, `README.md`).
    2. `layered`: separação clássica em camadas sob `internal/` (`models`, `types`, `service`, `handlers`, `routes`), roteamento em `internal/routes/routes.go` e injeção em `cmd/api/main.go`.
    3. `modular`: *package-by-feature* com módulos (`internal/<feature>/` com `model.go`, `types.go`, `service.go`, `handler.go`), roteamento em `internal/routes/routes.go` e injeção em `cmd/api/main.go`.
    4. `hexagonal`: *Ports & Adapters* com `internal/domain` (entidades e tipos), `internal/ports` (interfaces repository/service), `internal/application` (serviços de aplicação), `internal/adapters/postgres` (adaptador secundário), `internal/handlers` (adaptador primário HTTP), roteamento em `internal/routes/routes.go` e injeção em `cmd/api/main.go`.
    5. `clean arch`: Clean Architecture concêntrica com `internal/domain` (entidades e tipos), `internal/ports` (fronteiras repository/service), `internal/application` (casos de uso), `internal/infrastructure/persistence` (implementação de persistência), `internal/handlers` (controladores HTTP), roteamento em `internal/routes/routes.go` e injeção em `cmd/api/main.go`.
   - **Para Python**:
      - `flat`, `layered`, `modular`, `hexagonal` e `clean_arch`, com estruturas próprias sob `src/`.
   - **Para Node**:
      - runtimes `js` e `ts`; frameworks `raw`, `express`, `fastify`, `nest`; arquiteturas `flat`, `layered`, `modular`, `hexagonal` e `clean_arch`.

Cada arquitetura em Go possui seu próprio `README.md` detalhado explicando o funcionamento, princípios e comandos de execução.

---

## 2. Estrutura do Repositório

```text
crudding/
├── cmd/
│   └── crudding/
│       └── main.go              # Ponto de entrada mínimo (delega para internal/cli)
│   └── genall/
│       └── main.go              # Gera todas as combinações suportadas para validação
├── internal/
│   ├── cli/
│   │   ├── cli.go               # Registro de comandos, roteador Run e geração automática de --help
│   │   ├── new.go               # Comando padrão de criação de projeto (runNew)
│   │   ├── add_endpoint.go      # Comando "crudding add endpoint" (runAddEndpoint)
│   │   ├── add_db.go            # Comando "crudding add db" (runAddDB)
│   │   ├── add_skill.go         # Comando "crudding add skill" (runAddSkill): instala a skill embutida
│   │   ├── init.go              # Comando "crudding init" (runInit)
│   │   ├── add_template.go      # Comando "crudding add template" (runAddTemplate)
│   │   ├── template.go          # Comandos "crudding template list|use|export|import" (runTemplate)
│   │   ├── template_remote.go   # Comandos "crudding template pull|update" (templates vindos de repositórios git)
│   │   ├── remove_endpoint.go   # Comando "crudding remove endpoint" (runRemoveEndpoint)
│   │   ├── project_command.go   # "crudding commands" e o despacho de "add/remove <comando>" para as receitas do projeto
│   │   └── summary.go           # Resumo pós-comando (criado/alterado/editar/rota/próximo/aviso) e saída --json
│   ├── generator/
│   │   ├── common/
│   │   │   ├── files.go         # Utilitários de escrita de arquivos e template parsing
│   │   │   ├── scaffold.go      # Criação do projeto (Plan) e gravação do project.crud
│   │   │   ├── structure.go     # ListStructure (walk com ignore) e RecordCreated/RecordRemoved para directories/files
│   │   │   ├── patch.go         # Alterações em projeto existente (Patch): arquivos novos, pacotes Python e inserções em markers, com rollback (Journal para lotes)
│   │   │   └── remove.go        # Remoção de endpoint (RemovalPlan): exclusão de arquivos, limpeza de linhas e diretórios vazios
│   │   ├── custom/
│   │   │   ├── init.go          # Init: grava/atualiza directories e files no project.crud
│   │   │   ├── endpoint.go      # add/remove endpoint a partir do campo "template_endpoint" (endpoint de exemplo)
│   │   │   └── template.go      # Plan de "crudding template": cópia com troca de nome; Unlisted
│   │   ├── fields/
│   │   │   ├── fields.go        # Leitura e validação agnóstica dos campos tipados (nome:tipo[?])
│   │   │   └── sql.go           # DDL (CreateTable/DropTable) e BuildQueries SQL por dialeto
│   │   ├── langs/
│   │   │   ├── golang/
│   │   │   │   └── generate.go  # Opções Go (frameworks, arquiteturas, ORMs)
│   │   │   ├── node/generate.go   # Opções Node (runtimes, frameworks, arquiteturas, ORMs)
│   │   │   └── python/
│   │   │       └── generate.go   # Opções Python (frameworks, arquiteturas, ORMs)
│   │   ├── database.go          # Dispatcher de "crudding add db"
│   │   ├── command.go           # Comandos do projeto (.crudding/commands/<comando>.crud): receita -> common.Patch, registro e remoção
│   │   ├── generator.go         # Dispatcher central do gerador (motor orientado a manifests)
│   │   ├── endpoint.go          # Dispatcher de "crudding add endpoint" e "crudding remove endpoint"
│   │   ├── typed_endpoint.go    # Motor agnóstico de geração de endpoints com campos tipados
│   │   ├── endpoint_batch.go    # Lote atômico de "add endpoint" (AddTypedEndpoints): ordem pelos ref e rollback via common.Journal
│   │   ├── typed_views.go       # Interface TypedLanguage, registro de linguagens e views genéricas (fieldView/endpointView)
│   │   ├── typed_python.go      # Implementação de TypedLanguage para Python
│   │   └── typed_go.go          # Implementação de TypedLanguage para Go
│   ├── manifest/
│   │   └── manifest.go          # Leitura/escrita do project.crud (JSON) e busca nos diretórios pais
│   ├── project/
│   │   ├── config.go            # Configuração compartilhada do projeto
│   │   ├── name.go              # Leitura e sanitização de nome do projeto
│   │   └── project.go           # Utilitário de slugify (ProjectSlug)
│   ├── test/                    # Testes de integração e unidade de internal/
│   └── tui/
│       └── menu.go              # Menu Bubble Tea para seleção interativa
├── templates/                   # Arquivos de template (.tmpl) para cada stack
├── assets.go                    # embed.FS de templates/ (Templates) e de .agents/skills/crudding (Skill)
├── go.mod                       # Definição de módulo e dependências
├── go.sum
├── LICENSE
└── README.md
```

---

## 3. Fluxo de Execução

1. **Seleção Interativa (`internal/cli/new.go` & `internal/tui/menu.go`)**:
   - Pergunta a **Linguagem** (`python`, `go`, `node`).
   - Se `node`, pergunta o **Runtime** (`js`, `ts`).
   - Pergunta o **Framework** compatível com a linguagem selecionada.
   - Pergunta a **Arquitetura** (com opções dinâmicas dependendo da linguagem selecionada via `architectureOptionsFor`).
   - Se `go` ou `python`, pergunta o **Banco de Dados** (`nenhum`, `postgres`, `mysql`, `mongo`).
   - Lê e valida o **Nome do Projeto** via prompt de texto.
2. **Validação de Segurança (`internal/project/name.go`)**:
   - Rejeita caracteres inválidos e tentativas de path traversal (`..`, barras, etc.).
   - Garante que diretórios existentes nunca sejam sobrescritos (`internal/generator/common/files.go`).
3. **Geração dos Arquivos (`internal/generator/generator.go` e `internal/generator/custom/`)**:
   - Cada linguagem organiza seus templates sob `templates/langs/<lang>/`:
     - `frameworks/<fw>/`: arquivos específicos do framework (servidor/rotas/handler e dependências como `go.mod.tmpl`, `requirements.txt.tmpl`, `package.json.tmpl`);
     - `architectures/common/`: arquivos comuns compartilhados entre arquiteturas e frameworks (modelos, tipos, serviços, portas, `.gitignore`, etc.);
     - `architectures/<arch>/project.crud.tmpl`: manifesto da arquitetura mapeando origens (`from`) e destinos (`to`), diretórios e endpoint de exemplo.
   - O gerador renderiza o `project.crud.tmpl` com os dados da stack (`Runtime`, `Framework`, etc.) e usa o mesmo motor (`custom.Plan` + `common.Scaffold`) tanto para novos projetos quanto para templates customizados.
   - Se um banco de dados for selecionado na criação, o gerador adiciona a infraestrutura via `generator.AddDatabase` após o scaffold base.
   - Em caso de falha no meio do processo, o diretório gerado é limpo automaticamente (`defer os.RemoveAll`).

4. **Manifesto**: `common.Scaffold` grava `project.crud` (JSON, `internal/manifest`) na raiz de todo projeto gerado, por último, com `ignore` vazio e `directories`/`files` listando a estrutura gerada (`common.ListStructure`). Todo `project.crud` tem as mesmas chaves do gerado por `crudding init`: listas vazias são gravadas como `[]` (`Manifest.normalize`).

### `crudding add endpoint`

1. `manifest.Find` procura o `project.crud` a partir do diretório atual, subindo pelos pais.
2. `generator.CheckEndpointSupport` confirma que o campo `template_endpoint` do manifesto está preenchido e válido. Não há código por linguagem ou arquitetura para criar endpoints: tudo sai desse campo (ver "Campo `template_endpoint`" abaixo).
3. `project.ReadEndpointName` lê o nome (snake_case).
4. `custom.EndpointPatch` monta um `common.Patch` copiando o endpoint de exemplo (`Raw`) e duplicando as linhas dele nos arquivos de `register` (`Rewrites`).
5. `common.Apply` valida tudo antes de gravar (nada pode ser sobrescrito, todo arquivo de `register` menciona o exemplo) e desfaz as alterações se a gravação falhar.

**Lote** (`crudding add endpoint a ... -- b ... -- c ...`): `splitBatch` (`internal/cli/add_endpoint.go`) separa os argumentos em `--`, e cada parte é um `EndpointOptions` com flags próprias. Até um endpoint só passa por `generator.AddTypedEndpoints` (`internal/generator/endpoint_batch.go`), que recusa nomes repetidos, ordena pelos `ref` do lote (`orderByRefs`, recusando ciclos) e cria um endpoint por vez sobre o disco, para que cada um veja o `project.crud`, as rotas e a numeração de migrações do anterior. Cada `Apply` é chamado como `common.ApplyJournaled`, que registra num `common.Journal` os arquivos criados e o conteúdo original dos alterados; o `project.crud` entra no journal via `Journal.Keep`. Se um endpoint falhar, `Journal.Rollback` desfaz o lote inteiro. Um efeito em disco novo no fluxo de `add endpoint` precisa passar pelo journal, senão o rollback do lote deixa sobras.

### `crudding remove endpoint`

1. `manifest.Find` localiza a raiz do projeto e lê o `project.crud`.
2. `generator.CheckEndpointSupport` confirma que o campo `template_endpoint` está preenchido.
3. `project.ReadEndpointName` lê o nome (ou via argumentos `name:<nome>`, `n:<nome>` ou posicional).
4. Verifica se o endpoint está registrado no `project.crud`.
5. `custom.EndpointRemovalPlan` monta um `common.RemovalPlan`: as cópias a deletar, as pastas que devem ser excluídas se ficarem vazias e as linhas duplicadas nos arquivos de `register`.
6. `common.Remove` remove os arquivos, limpa as linhas das rotas, limpa pastas vazias e atualiza o manifesto `project.crud` com rollback caso haja erro na gravação.

### `crudding add db <postgres|mysql|mongo>`

1. `manifest.Find` localiza a raiz do projeto e lê o `project.crud`.
2. Valida o banco de dados informado (`postgres`, `mysql`, `mongo`).
3. `generator.AddDatabase` monta um `common.Patch`:
   - `docker-compose.yml` (se não existir cria, se já existir insere o novo serviço/volume);
   - `.env.example` com as variáveis de conexão;
   - pasta `migrations/` com a migração inicial (`.up.sql`/`.down.sql` para SQL e `.js` para Mongo);
   - em Go e Python, insere as configurações e funções de conexão dentro do `config/config.go` ou `config/config.py` existente nos markers `crudding:db-*`, suportando múltiplos bancos no mesmo arquivo; em Node grava o arquivo de conexão sob `src/database.{js,ts}`.
4. `common.Apply` valida a ausência de conflitos e grava os arquivos.
5. Atualiza dependências (`go.mod`, `requirements.txt` ou `package.json`) com os drivers do banco e atualiza o manifesto `project.crud` com o banco adicionado.

**Para uma linguagem ou arquitetura ter `add endpoint`**: o `project.crud.tmpl` da arquitetura deve gerar um endpoint de exemplo (`template`, com os arquivos de molde guardados em `.crudding/template/*` e uma cópia na estrutura do projeto) e preencher `template_endpoint` (`name`, `files`, `register`). O exemplo precisa de três coisas:
- todo arquivo dele tem o nome do exemplo no caminho (ou está sob `.crudding/template/`);
- o registro (rotas, imports, injeção de dependência) fica em linhas únicas que mencionam o exemplo, nos arquivos de `register`;
- nenhuma declaração de várias linhas do exemplo fica num arquivo compartilhado (por isso, no Go hexagonal/clean_arch, os DTOs e ports ficam em `template_types.go`, `template_repository.go` e `template_service.go`).

O `TestEndpointRoundTripAllCombinations` confere isso em todas as combinações. Node ainda não gera o campo. Os markers `crudding:db-*`, `crudding:compose-*` e `crudding:env` são do `add db` e não podem ser removidos dos templates.

### `crudding add template <pasta> [nome]` e `crudding template list|use|export|import|pull|update` (projetos-template)

Caminho paralelo ao registry: qualquer projeto vira template, e os templates são salvos em `~/.crudding/templates/`.

1. `crudding add template <pasta> [nome]` (`internal/cli/add_template.go`) copia o projeto de `<pasta>` para `~/.crudding/templates/<nome>` (usando `custom.Save`), garantindo um `project.crud` válido e renomeando o projeto para o nome do template. Se `<nome>` não for passado, solicita interativamente.
2. `crudding template list` lista todos os templates salvos em `~/.crudding/templates/`.
3. `crudding template use <template> <nome>` gera um novo projeto a partir de um template salvo (usando `generator.GenerateFromTemplate`).
4. `crudding template export <template> [destino]` empacota um template salvo em `.zip` (`custom.Export`), com o conteúdo sob a pasta `<template>/`; padrão `./<template>.zip`, nunca sobrescreve e recusa symlinks.
5. `crudding template import <arquivo.zip>` extrai um `.zip` e instala o template diretamente em `~/.crudding/templates/<template>` (`custom.Import`), sem perguntas interativas, validando caminhos/symlinks e sem sobrescrever templates existentes.
6. `crudding template pull <url> [nome] [--ref r] [--path p]` (`custom.Pull`, `internal/generator/custom/remote.go`) roda `git clone --depth 1` do git da máquina numa pasta temporária (sem prompts: `GIT_TERMINAL_PROMPT=0`; `--` antes da URL, URL/ref começando com `-` e o transporte `ext::` recusados), apaga o `.git`, confere que `--path` não escapa do clone (nem via symlink) e instala com `custom.Save`. A origem (`url`, `ref`, `path`, `commit`, `pulled_at`) fica em `~/.crudding/templates/.remotes.json` (`custom.RemotesFile`), fora da pasta do template para não ir para os projetos gerados nem para o `.zip` do `export`. `crudding template update <nome>` (`custom.Update`) clona de novo; se o commit for o mesmo não mexe em nada, senão move o template atual para `.<nome>.old`, roda o `Save` e restaura o antigo se falhar. `custom.List` ignora pastas ocultas, e `custom.Remove` apaga também a origem.
7. `custom.Init` grava (ou atualiza) o `project.crud` do diretório atual. Num manifesto novo: `name` = nome da pasta, `architecture: "custom"` e `ignore` vazio. Em seguida chama `common.ListStructure`, que aplica o `ignore` e grava `directories` e `files`.
8. `add db` recusa `architecture: "custom"` (`AddDatabase`). `add/remove endpoint` dependem só do campo `template_endpoint`, como em qualquer projeto.
9. Em `custom.Plan`, os arquivos sob `.crudding/commands/` (`isCommandAsset`) não perdem o `.tmpl` nem são renderizados: são os templates das receitas dos comandos do projeto. Os registros do campo `commands` são renomeados junto com o projeto (`renameCommandRuns`).

### Comandos do projeto (`crudding commands`, `add <comando>`, `remove <comando>`)

Receitas em `.crudding/commands/<comando>.crud` (`manifest.CommandsDir`), com templates em `.crudding/commands/<comando>/`. Formato e regras para usuários em `.agents/skills/crudding/references/commands.md`.

1. `cli.Run` só tenta uma receita quando `findCommand` não acha um comando embutido (`runProjectCommandArgs`): os embutidos sempre ganham. `add` exige a receita; `remove` também funciona só com o registro no `project.crud`.
2. `generator.LoadProjectCommand` lê a receita por um `os.Root` (symlinks não saem do projeto), decodifica com `DisallowUnknownFields` e valida `args` (no máximo um do tipo `name`), `files`, `inserts`, `append` e `merge`. `ProjectCommand.Bind` lê posicionais e `<arg>:<valor>`.
3. `RunProjectCommand` traduz a receita num `common.Patch` (o mesmo formato do `database.crud.tmpl` do `add db`, reaproveitando `fileWithMarker`, `withoutExisting`, `appendMissingLines`, `mergeJSON` e `addRewrite`), aplica com `common.Apply` usando a pasta do comando como `fs.FS` e grava a execução em `Manifest.Commands` (`CommandRun`: arquivos e pastas criados, blocos inseridos em arquivos que já existiam e arquivos alterados por append/merge).
4. Todo caminho renderizado passa por `renderPath`: relativo, dentro do projeto, fora do `project.crud` e de `.crudding/commands/`. Não relaxe essa verificação: receitas vêm de templates de terceiros.
5. `RemoveProjectCommand` usa só o `CommandRun`: apaga os arquivos, as pastas vazias e o primeiro bloco igual a cada inserção (`common.RemoveBlock`, via `LineRemoval.Block`, para não apagar linhas comuns como `}` em outros lugares). Blocos alterados e mudanças de append/merge viram avisos, não erros.

### Campo `template_endpoint` (endpoints personalizados)

É o único mecanismo de `add/remove endpoint` (`generator.AddEndpoint`/`RemoveEndpoint` chamam `custom.EndpointPatch`/`custom.EndpointRemovalPlan`). Os projetos gerados já trazem o campo apontando para o endpoint de exemplo (`template` em `.crudding/template/*`).

- O `add` copia `files` do endpoint de exemplo (`name`) trocando o nome por snake/kebab/Pascal/camel (`common.Patch.Raw`). Num exemplo de uma palavra só, o nome seguido de maiúscula (`templateRepo`) conta como camelCase. Palavras reservadas da linguagem são recusadas (`reservedNames`). Em cada arquivo de `register`, repete logo abaixo cada bloco de linhas consecutivas que menciona o exemplo (`common.Patch.Rewrites`).
- O `remove` apaga as cópias, as pastas cujo caminho contém o nome e as linhas correspondentes nos arquivos de `register` (`common.RemovalPlan`).
- Linhas que mencionam outro endpoint cujo nome contém o do exemplo (`order_item` com exemplo `item`) não contam como do exemplo (`endpointRecipe.others`).
- O endpoint `template` que fica na estrutura do projeto pode ser removido via `crudding remove endpoint template` (antes de limpar as linhas de `register`, o `BackupRegister` salva o arquivo de referência em `.crudding/template/<register>` para que futuros `add/remove endpoint` continuem funcionando). O molde dentro de `.crudding/template/*` nunca é removido, e `add endpoint template` continua bloqueado.
- `AddEndpoint`, `RemoveEndpoint` e `AddDatabase` mantêm `files`/`directories` em dia com `common.RecordCreated`/`RecordRemoved`, em qualquer projeto.

Como o template vem de fora do binário, todo caminho passa por `checkPaths` (`fs.ValidPath`, `filepath.IsLocal`, `project.crud` reservado), symlinks são rejeitados e o destino não pode ficar dentro da pasta do template. Não relaxe essas verificações.

### Campos tipados (`crudding add endpoint <nome> campo:tipo...`)

`generator.AddTypedEndpoint` (`internal/generator/typed_endpoint.go`) usa o mesmo `custom.EndpointPatch` (caminhos das cópias e linhas de `register`), mas troca o conteúdo de cada arquivo: renderiza `templates/langs/<lang>/fields/<from>`, onde `<from>` é o template que gerou o arquivo do exemplo no `architectures/<arch>/project.crud.tmpl`, e aplica a mesma troca de nomes (`custom.EndpointRenamer`). Textos vindos dos campos são protegidos dessa troca (`protect`). `fields/fields.crud.tmpl` lista os extras (teste, pacotes, linhas de dependências) e `fields/partials/` tem os `{{define}}` comuns. A sintaxe, os tipos e o SQL (DDL e `BuildQueries` por dialeto) ficam em `internal/generator/fields`. Cada linguagem suportada implementa a interface `TypedLanguage` (`internal/generator/typed_views.go`, registrada em `typedLanguages`: `typed_python.go` e `typed_go.go`), preenchendo os campos genéricos de `fieldView` (`.Name`, `.Type`, `.ModelType`, `.Tag`, `.Decl`, `.InDecl`, `.PatchDecl`, `.OutDecl`) e `endpointView` (`.ModelImports`, `.TypesImports`, `.SamplePayload`, `.UpdatePayload`, `.SQL`). Os campos não são guardados no `project.crud` (servem só para a geração inicial); o `remove endpoint` (`RemoveTypedEndpoint`) apaga também o teste (caminho calculado pelo `fields.crud.tmpl`) e mantém as migrações. Para suportar uma linguagem nova, adicione 1 arquivo implementando `TypedLanguage` e a pasta `templates/langs/<lang>/fields/`.

---

## 4. Comandos e Ambiente de Desenvolvimento

### Comandos Go Padrão
```sh
# Executar a CLI em desenvolvimento
go run ./cmd/crudding

# Salvar projeto como template e listar
go run /caminho/do/crudding/cmd/crudding add template ./meu-projeto meu-template
go run /caminho/do/crudding/cmd/crudding template list
go run /caminho/do/crudding/cmd/crudding template use meu-template meu-app

# Adicionar um endpoint a um projeto gerado (rodar dentro do projeto)
go run /caminho/do/crudding/cmd/crudding add endpoint

# Instalar a skill do crudding no diretório atual
go run /caminho/do/crudding/cmd/crudding add skill

# Executar verificações e testes unitários
go vet ./...

# Executar testes unitários
go test ./...

# Gerar todas as combinações de linguagem/framework/arquitetura em ./generated
make genall

# Instalar o binário localmente
go install ./cmd/crudding
# ou via Makefile
make install
```

### Nota sobre Ambientes em Containers / Flatpak (OSTree)
Se você estiver executando em uma sandbox ou terminal de IDE flatpak (ex: VS Code Flatpak) onde o binário `go` está apenas no host:
```sh
flatpak-spawn --host sh -c 'cd /caminho/do/projeto && go test ./...'
```

---

## 5. Diretrizes para Agentes de Código

Ao implementar novas features, correções ou refatorações neste repositório:

1. **Zero dependências extras desnecessárias**:
   - O projeto utiliza a biblioteca padrão do Go sempre que possível (`text/template`, `io/fs`, `embed`, `path/filepath`). A única dependência externa principal é `bubbletea`.
2. **Preservação de Templates e Embed**:
   - Ao adicionar novos templates dentro de `templates/`, certifique-se de que os nomes e caminhos correspondam exatamente às referências nos geradores de cada linguagem.
   - Lembre-se de que `assets.go` utiliza `//go:embed all:templates`, portanto os caminhos dentro do `embed.FS` contêm o prefixo `templates/...`.
3. **Tratamento de Erros e Limpeza**:
   - Sempre use `fmt.Errorf("...: %w", err)` para empacotamento semântico de erros.
   - Mantenha a proteção contra sobrescrita acidental de diretórios.
4. **Adicionando Novos Frameworks ou Arquiteturas**:
   - Atualize `frameworkOptionsFor` e `architectureOptionsFor` em `cmd/crudding/main.go`.
   - Adicione no mapa de arquiteturas/layouts no respectivo pacote (`internal/generator/<lang>/generate.go`).
   - Crie os templates correspondentes sob `templates/<lang>/`.
   - Adicione os casos de teste em `internal/test/`.
