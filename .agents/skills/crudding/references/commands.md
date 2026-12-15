# Comandos do Projeto (`.crudding/commands/<comando>.crud`)

Um projeto pode ter comandos próprios além dos embutidos. Cada receita em `.crudding/commands/<comando>.crud` vira `crudding add <comando>`, e `crudding remove <comando>` desfaz uma execução. Os templates da receita ficam em `.crudding/commands/<comando>/`.

```sh
crudding commands                                   # lista os comandos do projeto e as execuções registradas
crudding add worker --help                          # ajuda gerada a partir da receita
crudding add worker email_sender queue:emails       # posicionais na ordem de args, ou <arg>:<valor>
crudding add worker report --json                   # resumo em JSON (created, modified, next)
crudding remove worker email_sender                 # apaga os arquivos criados e as linhas inseridas
```

Os comandos embutidos (`endpoint`, `db`, `auth`, `template`, `skill`) têm prioridade: uma receita com um desses nomes é ignorada (`crudding commands` avisa).

## Formato da receita

```jsonc
{
  "summary": "cria um worker de fila",
  "once": false,                       // true: só roda uma vez até ser desfeito (ex.: cors)
  "args": [
    { "name": "name", "type": "name", "help": "nome do worker" },     // snake_case, obrigatório, no máximo um
    { "name": "queue", "default": "default", "help": "fila" },        // type "string" é o padrão
    { "name": "mode", "choices": ["sync", "async"], "default": "async" }
  ],
  "files": [                           // arquivos novos; from é relativo a .crudding/commands/<comando>/
    { "from": "worker.go.tmpl", "to": "internal/workers/{{.name.Snake}}/worker.go" },
    { "from": "logo.png", "to": "static/{{.name}}.png", "raw": true }   // raw: copia sem text/template
  ],
  "inserts": [                         // linhas logo antes do marker (com a indentação dele)
    { "into": "cmd/api/main.go", "marker": "// crudding:workers", "lines": ["go workers.Start{{.name.Pascal}}(ctx)"] },
    { "marker": "# crudding:routes", "from": "route.py.tmpl", "unique": true }   // sem into: o único arquivo de files com o marker
  ],
  "append": [                          // acrescenta ao fim as linhas que o arquivo ainda não tem
    { "into": "go.mod", "lines": ["require github.com/hibiken/asynq v0.24.1"] }
  ],
  "merge": [                           // mescla no JSON do arquivo
    { "into": "package.json", "value": { "scripts": { "worker:{{.name.Kebab}}": "node worker.js" } } }
  ],
  "next": ["go mod tidy"]              // comandos sugeridos no resumo
}
```

Campos desconhecidos são erro. `inserts`, `append` e `merge` aceitam o conteúdo direto (`lines`/`value`) ou um template (`from`), um dos dois.

## Dados nos templates

Todo texto da receita (`to`, `into`, `lines`, `value`, `next`) e os arquivos de `from` passam pelo `text/template`, com chave ausente sendo erro:

- argumentos no nível de cima: `{{.queue}}`; o argumento do tipo `name` imprime o snake_case (`{{.name}}`) e tem `{{.name.Snake}}`, `{{.name.Kebab}}`, `{{.name.Pascal}}` e `{{.name.Camel}}`;
- dados do projeto em `.Project`: `ProjectName`, `ProjectSlug`, `Language`, `Runtime`, `Framework`, `Architecture`, `Database`, `ORM` (mais os `vars` do `project.crud`, se houver);
- função `replace` (`{{replace .queue "-" "_"}}`).

## Regras e garantias

- Tudo é validado antes de gravar (arquivo novo que já existe, marker ausente ou repetido, template inválido); se a gravação falhar no meio, nada fica pela metade.
- Caminhos gerados precisam ficar dentro do projeto e não podem ser o `project.crud` nem `.crudding/commands/`. A leitura das receitas e templates passa por um `os.Root`, então symlinks não saem do projeto.
- Cada execução é registrada no campo `commands` do `project.crud` (arquivos e pastas criados, blocos inseridos, arquivos alterados por append/merge). Rodar de novo com o mesmo `name` é recusado.
- `remove` usa só esse registro (funciona mesmo sem a receita): apaga os arquivos e as pastas que ficarem vazias e tira o primeiro bloco igual ao inserido. Se o bloco mudou, avisa em vez de apagar. Alterações de `append`/`merge` (dependências) não são revertidas; o resumo avisa.
- Comandos com `name` exigem o nome no `remove` quando houver mais de uma execução.
- As receitas viajam com o projeto: `add template`, `template use`, `export`/`import` levam `.crudding/commands/` (rode `crudding init` depois de criar uma receita à mão, para ela entrar em `files`). Em `template use`, os `.tmpl` dessa pasta não são renderizados nem renomeados.
